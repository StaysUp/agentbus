package runner

// A running turn's own update (queue/turnupdate.go; plans/DESIGN_one_writer.md
// section 1). One writer per copy: the runner writes the folder's changes into
// a running turn's copy only at a moment its agent waits for the model, at
// the turn's next main-thread model call after the agent asked (update_files).
// The gateway's own replay asks the runner for the turn's notes there
// (TakeNotes): the runner first merges (isolation.UpdateInTurn: the copy is
// saved as it stands, the folder merged in, the result written path by
// path, never over a change made since the save), then gives its answer as
// a note on that same call: which files came in, which have conflict
// markers, which it did not write over, and what a file held when it was
// replaced at the last moment (kept in the copy's private git, never as a
// file): the note gives that text itself, up to keptInNote, and the answer
// of the agent's next update_files gives what a note could not show whole.
// Nothing the agent reads names git or where the copy's private git is.
// Processes the agent started may still run then.
//
// Nothing about a merge lives in the runner's memory. The copy's private
// git holds what each merge did, written before any file of the copy is,
// and the turn's own changes, its end and a later runner all read it there
// (isolation.UpdatesBetween).
//
// The runner hears an ask on its heartbeat, and asks control at each
// main-thread call of a turn in a copy, so the merge is made at the call
// right after the tool's answer. An ask still open when the agent ends is
// done before the end checkpoint.
//
// The turn's own changes never hold a merge: they are its edits from its
// start to the first merge's ours, from each merge to the next one's ours,
// and from the last merge to its end (git's first-parent view). A conflict
// the agent resolves is its edit. Each merge rides on the turn's end
// (Result.Updates), and control moves the folder's baseline with it.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/workspace"
)

// askTimeout bounds the one call to control a main-thread model call may
// wait for, to hear an ask.
const askTimeout = 2 * time.Second

// heardUpdate keeps what control says of the turn's asks.
func (at *attempt) heardUpdate(u *queue.UpdateAsk) {
	if u == nil {
		return
	}
	at.mu.Lock()
	defer at.mu.Unlock()
	if u.Asks > at.updAsks {
		at.updAsks = u.Asks
	}
	if at.updBase == "" {
		at.updBase = u.Base
	}
}

// localNote keeps a note the runner itself gives the turn, such as an
// update's answer, to go with its next main-thread call. Its id is below
// zero: it is no note of control's, and the record holds it as given.
func (at *attempt) localNote(text string) {
	at.mu.Lock()
	defer at.mu.Unlock()
	at.local--
	at.notes = append(at.notes, queue.Note{ID: at.local, Text: text})
}

// updateIfAsked makes the merges the turn's agent asked for and has not had
// yet, at a main-thread model call (TakeNotes).
func (at *attempt) updateIfAsked() {
	if at.space == nil {
		return
	}
	// Control is asked at every main-thread call, so an ask is answered at
	// the call right after the tool's answer, whether or not a note told
	// the agent to ask.
	at.mu.Lock()
	listen := at.updAsks == at.updDone
	at.mu.Unlock()
	if listen {
		at.beatNow()
	}
	at.mu.Lock()
	asked := at.updAsks > at.updDone
	at.updDone = at.updAsks
	at.mu.Unlock()
	if asked {
		at.localNote(at.update())
	}
}

// updateAtEnd makes the merge of an ask still open when the turn's agent
// has ended: the ask was recorded, so it is done, before the end checkpoint.
// No agent is left to read its answer; what it left for a look rides on the
// turn's end, and an apply checks it.
func (at *attempt) updateAtEnd() {
	if at.space == nil {
		return
	}
	at.beatNow()
	at.mu.Lock()
	asked := at.updAsks > at.updDone
	at.updDone = at.updAsks
	at.mu.Unlock()
	if asked {
		at.update() // its words may quote a file: never logged
		at.r.cfg.Logf("job %s: an update asked for was made at the turn's end", at.job.ID)
	}
}

// beatNow asks control at once what a heartbeat would say.
func (at *attempt) beatNow() {
	ctx, cancel := context.WithTimeout(context.Background(), askTimeout)
	defer cancel()
	var b jobs.AttemptBeat
	if status, err := at.post(ctx, "heartbeat", jobs.AttemptCall{Number: at.a.Number}, &b, nil); err == nil && status == 200 {
		at.heardNotes(b.Notes)
		at.heardUpdate(b.Update)
	}
}

// update makes one merge and answers it in words for the agent. The answer
// also gives what the turn's earlier updates kept and their notes could not
// show whole.
func (at *attempt) update() string {
	var earlier string
	if before, err := isolation.UpdatesBetween(at.space, at.start, ""); err == nil {
		for _, u := range before {
			earlier += keptWhole(u.Kept, at.readKept, at.keptWasShown)
		}
	}
	return at.merge() + earlier
}

// keptKey names one kept content of one path.
func keptKey(k isolation.Kept) string { return k.Path + "\x00" + k.Blob }

// keptWasShown says whether a note or an answer showed k whole, and with
// shown it records that one did.
func (at *attempt) keptWasShown(k isolation.Kept, shown bool) bool {
	at.mu.Lock()
	defer at.mu.Unlock()
	if shown {
		if at.keptShown == nil {
			at.keptShown = map[string]bool{}
		}
		at.keptShown[keptKey(k)] = true
	}
	return at.keptShown[keptKey(k)]
}

// readKept reads what an update kept, from the copy.
func (at *attempt) readKept(k isolation.Kept) ([]byte, error) {
	return isolation.KeptContent(at.space, k)
}

// merge makes one merge and answers it in words for the agent.
func (at *attempt) merge() string {
	const kept = " Your files are as you left them."
	s, sp := at.space, at.job.Spec
	b, ok := isolation.Get(s.Backend)
	if !ok {
		return "AgentBus could not read your copy, so nothing was taken in." + kept
	}
	r := at.r
	if r.cfg.Folders == nil || sp.Machine != r.cfg.Folders.Machine() {
		return "Your folder is on another machine than your copy, so it cannot be taken in during a turn yet." + kept
	}
	paths := func(ref string) (string, bool) {
		if ref == "" {
			ref = sp.FolderRef
		}
		return r.folderPath("", ref, sp.Machine)
	}
	const again = "AgentBus could not take in your folder's changes just now. Your own edits are saved. Call update_files again to try once more."
	// The base control named. The copy's git knows of any merge newer than
	// it, and the merge starts from that one (isolation's mergeBase).
	at.mu.Lock()
	base := at.updBase
	at.mu.Unlock()
	res, err := b.UpdateInTurn(s, base, paths)
	// An earlier update this call finished is told in full first, whatever
	// this call's own merge came to.
	var earlier string
	for _, u := range res.Finished {
		earlier += at.finishedText(b, u) + " "
	}
	switch {
	case errors.Is(err, isolation.ErrNoFolder):
		return earlier + "Your folder is not where it was, so nothing was taken in." + kept
	case errors.Is(err, isolation.ErrNoUpdate):
		return earlier + "This workspace's copy cannot take in your folder's changes, during a turn or between turns, so nothing was taken in. Calling update_files again will not change that." + kept
	case errors.Is(err, isolation.ErrNoSwap):
		return "AgentBus cannot swap files into your copy in one step on this disk, so it cannot take in your folder's changes safely while your turn runs." + kept + " They are taken in between turns."
	case err != nil:
		r.cfg.Logf("job %s: the update could not be made: %s", at.job.ID, err)
		return earlier + again
	case !res.Clean:
		return earlier + unmergeableText(res) + kept
	}
	text := at.took(b, isolation.Update{Ours: res.Ours, Merged: res.Merged, Unresolved: res.Unresolved, Left: res.Left, Kept: res.Kept})
	switch {
	case text != "":
		return earlier + text
	case earlier != "":
		return earlier + "Your folder has no changes since then."
	}
	return "Your folder had no changes to take in. Your files are as they were."
}

// unmergeableText says why a merge took nothing in: the files conflict
// markers cannot show, and the other conflicting files held back with them.
// Only the first are named as ones markers cannot show (gap audit
// 2026-12-09, N6: a merge named twelve files so, most of them text).
func unmergeableText(res isolation.UpdateResult) string {
	cannot := res.Unmergeable
	if len(cannot) == 0 {
		cannot = res.Conflicts
	}
	var rest []string
	for _, c := range res.Conflicts {
		if !slices.Contains(cannot, c) {
			rest = append(rest, c)
		}
	}
	text := "Nothing was taken in: " + strings.Join(cannot, ", ") + " changed both in your files and in the folder, in a way conflict markers cannot show (not text, a link, or removed on one side)."
	if len(rest) > 0 {
		with := "it"
		if len(cannot) > 1 {
			with = "them"
		}
		text += " Other files changed on both sides were held back with " + with + ": " + strings.Join(rest, ", ") + "."
	}
	return text
}

// took says, for the agent, all that update u did, from its record: the
// files it took in, the files with conflict markers, the files left for a
// look and what was kept of them. "" when it changed nothing. Every answer
// about an update is made here, whichever call or start finished its write.
func (at *attempt) took(b isolation.Backend, u isolation.Update) string {
	var in []string
	if c, err := b.Diff(at.space, u.Ours, u.Merged); err == nil {
		for _, f := range c.Files {
			if !slices.Contains(u.Left, f.Path) {
				in = append(in, f.Path)
			}
		}
	}
	if len(in) == 0 && len(u.Left) == 0 {
		return ""
	}
	text := "Your folder had no changes AgentBus could take in."
	if len(in) > 0 {
		text = "AgentBus took your folder's changes into your files: " + countFiles(len(in)) + " (" + strings.Join(in, ", ") + ")."
	}
	var marked []string
	for _, p := range u.Unresolved {
		if !slices.Contains(u.Left, p) {
			marked = append(marked, p)
		}
	}
	if len(marked) > 0 {
		text += " " + countFiles(len(marked)) + " changed both in your files and in the folder, and now " +
			holds(len(marked)) + " both sides between conflict markers (<<<<<<< and >>>>>>>): " +
			strings.Join(marked, ", ") + ". Resolve them, then go on."
	}
	if len(u.Left) > 0 {
		text += " " + leftText(u.Left, u.Kept, at.readKept, at.keptWasShown)
	}
	if len(marked) == 0 && len(u.Left) == 0 {
		text += " Your own edits are kept."
	}
	return text
}

// finishedText is the answer for update u, which stopped part way and was
// finished later: the same full answer as if it had not stopped.
func (at *attempt) finishedText(b isolation.Backend, u isolation.Update) string {
	text := "An earlier update of your files stopped part way, and AgentBus has finished it."
	if t := at.took(b, u); t != "" {
		text += " " + t
	}
	return text
}

// keptInNote is how much of a kept text a note shows; keptInAnswer how
// much of any kept content the next update_files' answer gives.
const (
	keptInNote   = 64 << 10
	keptInAnswer = 1 << 20
)

// isText says content can be shown as it is.
func isText(content []byte) bool {
	return utf8.Valid(content) && !bytes.ContainsRune(content, 0)
}

// shown is text between two plain lines that name its path.
func shown(path, text string) string {
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return "\n----- " + path + ", as it was -----\n" + text + "----- end of " + path + " -----\n"
}

const keptSaved = " when it was replaced is saved outside your files, so it never reaches the person's folder."

// leftText says, for the agent, which files changed while an update was
// written (left), and what a file held when it was replaced (kept): the
// text itself, up to keptInNote. For a longer text, or content that is not
// text, it says the next update_files' answer gives it (keptWhole).
//
// seen records each kept content the note shows whole (seen(k, true)), so
// a later answer gives only the others.
func leftText(left []string, kept []isolation.Kept, read func(isolation.Kept) ([]byte, error), seen func(isolation.Kept, bool) bool) string {
	text := countFiles(len(left)) + " changed while AgentBus was taking the folder's changes in (a command of yours may still run): " +
		strings.Join(left, ", ") + ". Where both versions are text they are joined, with conflict markers (<<<<<<< and >>>>>>>) where they meet."
	for _, k := range kept {
		content, err := read(k)
		switch {
		case err != nil:
			text += " What " + k.Path + " held" + keptSaved + " AgentBus could not read it back just now. Call update_files again and its answer gives it."
		case k.Link:
			text += " The link " + k.Path + " pointed at " + strconv.Quote(string(content)) + " when it was replaced."
			seen(k, true)
		case !isText(content):
			text += " What " + k.Path + " held" + keptSaved + " It is not text (" + strconv.Itoa(len(content)) +
				" bytes). Call update_files again and its answer gives it."
		case len(content) > keptInNote:
			cut := keptInNote
			for cut > 0 && !utf8.RuneStart(content[cut]) {
				cut--
			}
			text += " What " + k.Path + " held" + keptSaved + " Its first part:" + shown(k.Path, string(content[:cut])+
				"\n----- cut here: "+strconv.Itoa(len(content)-cut)+" bytes more -----") +
				"Call update_files again and its answer gives all of it."
		default:
			text += " What " + k.Path + " held" + keptSaved + " It held:" + shown(k.Path, string(content))
			seen(k, true)
		}
	}
	if len(kept) > 0 {
		text += " Take what you need from there into your files."
	}
	return text + " Look at these files before you go on. The person cannot apply one of them until you have changed it."
}

// keptWhole gives, in the answer of a later update_files, what earlier
// updates kept and no note or answer showed whole (seen): a text in full, a
// link's target, and content that is not text in base64, each up to
// keptInAnswer. What it gives whole it records as shown.
func keptWhole(kept []isolation.Kept, read func(isolation.Kept) ([]byte, error), seen func(isolation.Kept, bool) bool) string {
	var text string
	for _, k := range kept {
		if seen(k, false) {
			continue
		}
		content, err := read(k)
		switch {
		case err != nil:
			text += " What " + k.Path + " held when an earlier update replaced it could not be read back just now. Call update_files again to try once more."
			continue
		case k.Link:
			text += " The link " + k.Path + " pointed at " + strconv.Quote(string(content)) + " when an earlier update replaced it."
		case len(content) > keptInAnswer:
			text += " What " + k.Path + " held when an earlier update replaced it is " + strconv.Itoa(len(content)) +
				" bytes, too large for AgentBus to show you. It stays saved outside your files."
		case isText(content):
			text += " What " + k.Path + " held when an earlier update replaced it, in full:" + shown(k.Path, string(content))
		default:
			text += " What " + k.Path + " held when an earlier update replaced it is not text (" + strconv.Itoa(len(content)) +
				" bytes). Here it is in base64:" + shown(k.Path, base64.StdEncoding.EncodeToString(content))
		}
		seen(k, true)
	}
	return text
}

// finishPartWay finishes forward every update a turn of this copy left part
// way (the runner stopped while it wrote), before the turn's start: no turn
// runs, so the runner is the only writer. The merge is in the copy's git
// after the turn's start checkpoint, so this turn's end reports it; its
// answer goes to the turn as a note. why, when the copy could not be made
// whole, refuses the turn.
func (at *attempt) finishPartWay() (why string) {
	done, err := isolation.FinishUpdates(at.space)
	if err != nil {
		at.r.cfg.Logf("job %s: an update left part way could not be finished: %s", at.job.ID, err)
		return "an update of the workspace's files stopped part way and could not be finished, so the turn did not start"
	}
	b, ok := isolation.Get(at.space.Backend)
	for _, u := range done {
		if ok {
			at.localNote(at.finishedText(b, u))
		}
	}
	return ""
}

// ownChanges is what the turn changed from start to end, without the
// merges its agent asked for: each segment of its own edits, joined. The
// merges are read from the copy's private git.
func (at *attempt) ownChanges(b isolation.Backend, end string) (workspace.Changes, error) {
	ups, err := isolation.UpdatesBetween(at.space, at.start, end)
	if err != nil {
		return workspace.Changes{}, err
	}
	if len(ups) == 0 {
		return b.Diff(at.space, at.start, end)
	}
	var parts []workspace.Changes
	from := at.start
	for _, u := range ups {
		c, err := b.Diff(at.space, from, u.Ours)
		if err != nil {
			return workspace.Changes{}, err
		}
		parts = append(parts, c)
		from = u.Merged
	}
	c, err := b.Diff(at.space, from, end)
	if err != nil {
		return workspace.Changes{}, err
	}
	// A file the turn removed after it had changed it is listed with its
	// size at the start, which only a diff from the start holds: read once,
	// if such a file is there.
	var direct map[string]int64
	startSize := func(path string) (int64, bool) {
		if direct == nil {
			direct = map[string]int64{}
			if d, err := b.Diff(at.space, at.start, end); err == nil {
				for _, f := range d.Files {
					if f.Change == "deleted" {
						direct[f.Path] = f.Size
					}
				}
			}
		}
		n, ok := direct[path]
		return n, ok
	}
	out := workspace.Join(append(parts, c), startSize)
	out.From, out.To = at.start, end
	return out, nil
}

// publishUpdates puts the two sides of each merge made between the turn's
// start and end checkpoints in control's store, for the turn's end: the
// folder as the merge read it, the new baseline an apply writes against,
// and the merge. The merges are read from the copy's private git, so a
// runner that started again since still sends them.
func (at *attempt) publishUpdates(ctx context.Context, start, end string) ([]queue.UpdateResult, error) {
	ups, err := isolation.UpdatesBetween(at.space, start, end)
	if err != nil {
		return nil, localErr(err)
	}
	var out []queue.UpdateResult
	for _, u := range ups {
		from, err := at.r.publish(ctx, at.space, u.Theirs)
		if err != nil {
			return nil, err
		}
		to, err := at.r.publish(ctx, at.space, u.Merged)
		if err != nil {
			return nil, err
		}
		res := queue.UpdateResult{From: from, To: to, TheirsCheckpoint: u.Theirs, MergedCheckpoint: u.Merged, Unresolved: u.Unresolved}
		// Every path the write left as it was, with what it held then: an
		// apply refuses one the copy still holds so.
		for _, p := range u.Left {
			res.Left = append(res.Left, queue.LeftFile{Path: p, Hash: u.LeftAs[p]})
		}
		out = append(out, res)
	}
	// The updates ride on the finish whole, before its changes are fitted
	// to what is left: past their share of the body they cannot, and a
	// turn whose updates control cannot hold ends failed rather than leave
	// out a path an apply must refuse.
	if len(mustJSON(out)) > maxUpdatesBody {
		return nil, &localError{errUpdatesTooLarge}
	}
	return out, nil
}

// maxUpdatesBody is the share of a finish's body a turn's updates may take:
// the changes get the rest.
var maxUpdatesBody = jobs.MaxBody / 2

// errUpdatesTooLarge: the turn's updates name more files than a finish
// can carry.
var errUpdatesTooLarge = errors.New("the folder's changes it took in name too many files to report")

func countFiles(n int) string {
	if n == 1 {
		return "1 file"
	}
	return strconv.Itoa(n) + " files"
}

func holds(n int) string {
	if n == 1 {
		return "holds"
	}
	return "hold"
}

func them(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}
