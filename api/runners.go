package api

// GET /api/v0/runners: the runners control knows, one per machine, for a
// person. Each machine is named by its own id, con_ and 16 hex digits
// (queue/machines.go); a runner row's sign-in id (run_...) never leaves
// control. Each runner is its report (runnerReports), the one source that
// GET /api/v0/runners/{id}, GET /api/v0/harnesses and GET /api/v0/folders
// read too: a new fact is a new section of it, never a new route. The runner protocol, under /api/v0/runner/, is the machines' side;
// this is the read of it a screen shows, and the person's decisions: a code
// that lets a machine join, and the end of one. It holds no token: a
// runner's token is stored only as its hash, and that stays in the queue.

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// RunnerHomeLogin is one agent home's login as control reads it now, with
// its own age.
type RunnerHomeLogin struct {
	queue.HomeLogin
	ReportedAt *time.Time `json:"reported_at,omitempty" doc:"When control last heard a probe of this machine's agent homes, by control's clock: these rows' own age, apart from the harness rows'."`
	Reason     string     `json:"reason,omitempty" doc:"Why login reads unknown whatever the probe said: stale (no probe of homes for 3 intervals), not_reported (none yet) or older_agentbus. Absent while the rows hold."`
}

// RunnerInfo is one runner in GET /api/v0/runners.
type RunnerInfo struct {
	Viewed viewed `json:"-"`
	ID     string `json:"id" doc:"The machine's id (con_ and 16 hex digits): the id the machine makes once and keeps in its data folder, so it stays the same when the machine signs in again. Every route names the machine by it (GET /api/v0/runners/{id}, remove, turns-at-once), as do a session's machine, GET /api/v0/harnesses, GET /api/v0/folders and the runner.* events. The same as machine."`
	Name   string `json:"name" doc:"The name it enrolled with, such as its machine's."`
	// KeyID is queue.Runner.Key.
	KeyID string `json:"key_id,omitempty" names:"key,leave" doc:"The key the machine joined with, set once as it joined: the one that made its join code (before 0.8.1, or the one that approved it by hand), or the root key for the runner of agentbus up. It says whose machine it is: that key and those above it alone may change it. Absent for a machine that joined before this was recorded, and when your key may not read that key (getKey)."`
	Role  string `json:"role" doc:"runner: the one program of its machine, which holds its folders and runs its sessions. connector: a connector of a build before 0.5, which takes no work from this build."`
	// Machine is the machine's id, the same as ID: a new session names it.
	Machine  string    `json:"machine" doc:"The machine's id, the same as id: a new session on this machine names it as machine, with a folder typed for that machine."`
	Online   bool      `json:"online" doc:"It asked control for work in the last minute."`
	LastSeen time.Time `json:"last_seen" doc:"When it last asked control for work. When it never has (never_connected), when it joined."`
	// NeverConnected and NotRunning are queue.Runner's Never and NotRunning.
	NeverConnected bool            `json:"never_connected,omitempty" doc:"True when the machine joined and its runner has not run since, so control knows nothing of what is installed there. False for one that ran and went away. Absent when false."`
	NotRunning     string          `json:"not_running,omitempty" doc:"While online is false: why, and what to run on the machine, in at most 300 bytes for a person. Such as: mac has joined, but its runner is not running. Run on it: agentbus runner -server and the address the machine joined at, in backticks, as it is to be run. If it joined with AGENTBUS_RUNNER_HOME set, set that first: control does not know that folder. Every other answer about this machine says it in the same words. Absent while it is online."`
	Enrolled       time.Time       `json:"enrolled" doc:"When it enrolled."`
	Capacity       int             `json:"capacity" doc:"Its machine's turns at once: the most delegated turns it runs at once. The value set on its row (PUT /api/v0/runners/{id}/turns-at-once), or when nobody set one, the default its runner reported (inventory.turns). Turns the person sends are not counted."`
	CapacitySet    bool            `json:"capacity_set" doc:"True when capacity is a value set on its row, by the person or carried over from a setting made before 0.6.11; false when it is the machine's default."`
	Delegated      RunnerDelegated `json:"delegated" doc:"Its delegated turns (turns agents started): how many it may run at once, and how many it runs now."`
	Labels         []string        `json:"labels" doc:"Every label a job's labels are matched against, sorted: those its runner gives (its -labels, which each of its beats replaces) and those set on the machine through the API (labels_set). A label is a name, or a name@version such as claude@2.1.358, matched as written. Empty when none."`
	LabelsSet      []string        `json:"labels_set" doc:"The labels set on the machine through the API (PUT /api/v0/runners/{id}/labels/{label}), sorted: a beat of its runner never changes them, and they stay when the runner restarts or the machine signs in again. Who set each is on its runner.label_set event. Empty when none."`
	OS             string          `json:"os,omitempty" doc:"Its operating system, as Go names it, such as linux or darwin. Absent before its first report."`
	Arch           string          `json:"arch,omitempty" doc:"Its processor, as Go names it, such as amd64 or arm64. Absent before its first report."`
	Version        string          `json:"version,omitempty" doc:"The AgentBus release its runner runs, as its last report said: such as 0.8.0, or dev for a build from a clone. Absent before its first report, and from a runner of 0.7.8 or before, which reports none: on a machine with generation set, absent means 0.7.8 or before."`
	// Harnesses: the runner's last probe of each harness.
	Harnesses []RunnerProbe        `json:"harnesses" doc:"Its last report of each CLI, in the order it reported them: one row per harness in the registry, and from 0.7.1 per custom agent. Empty for a connector, and before its first report."`
	Folders   []queue.RunnerFolder `json:"folders" names:"folder:Ref,leave" doc:"Its report's folders, each as GET /api/v0/folders lists it, which is a view of this section. None for a turn that works in no folder, as there. Empty before its first report, and when it holds none."`
	Copies    *queue.CopiesReport  `json:"copies,omitempty" doc:"Retired in 0.7.7 with Copy: no runner reports it."`
	Logins    []RunnerHomeLogin    `json:"logins,omitempty" names:"agent:Agent,leave" doc:"Each agent home on the machine that holds a tool's config folder: its path (home), whether the tool is signed in there on a login of the home's own (login, by the tool's status command run on the machine with its config folder at that home), whether it holds one at all (own), and line, the tool's own sign-in line for that home, which you run on the machine to sign the agent in. AgentBus runs no sign-in. A turn of the agent on access subscription runs on the home's login or ends failed, naming line: it never uses your own login. The rows have their own age, reported_at, apart from the harness rows': once it is 3 probe intervals old every row reads unknown. Absent from a runner before protocol 18, and when the machine holds no such home. The home of an agent whose login is machine or none (GET /api/v0/agents) has no row: it needs no login of its own."`
	Storage   *queue.StorageReport `json:"storage,omitempty" doc:"What its runner's own folder holds, by kind, and the free space on that folder's disk, as its runner measured it: control only reads it, and no path is in it. state, taking and why say how its disk stands against the runner's marks and whether it asks for new turns; freed_bytes what it cleared to make room; outside_bytes what else uses its disk. unrecorded is what the runner found in its work folder that it has no record of, such as a folder made there by hand: it never uses it and never removes it. Absent from a runner before protocol 16, and until its first walk of its folder ends."`
	Load      *queue.LoadReport    `json:"load,omitempty" doc:"How much memory the machine has left and how busy its CPUs are, as its runner measured them at its last probe, over the time since the probe before (a minute by default). Control keeps only the newest and works nothing out from it. It is as old as reported_at says: a machine that stopped reporting keeps its last one. A change of it sends no runner.reported event. A number its system does not give is absent, never 0. Absent before its first report, and from a runner before protocol 29."`
	Wall      *RunnerWall          `json:"wall,omitempty" doc:"From a runner of a build before 0.8: its last probe of the wall it could put around a turn. No turn runs in one now, so no turn waits for it. Absent from a newer runner, which probes none."`
	// The report's own facts (queue/report.go).
	ReportedAt *time.Time       `json:"reported_at,omitempty" doc:"When control last heard that its report still stands, by control's clock: a report, or a beat naming the report's generation. The runner probes its CLIs every interval (a minute by default) and beats after each probe. Once this is 3 intervals old every row's login reads unknown with reason stale, though online may still be true: online says the machine asks for work, this says its report is fresh. Absent while its runner has not reported its CLIs since it started, as for the few seconds its first probe takes: harnesses is then empty, and a client says the machine is still checking, not that a CLI is signed out. A runner.reported event says when it lands."`
	Generation int64            `json:"generation,omitempty" doc:"The generation of the report control holds: its runner's own counter, which grows with each report that replaces the last. A beat that confirms the report leaves it as it is. Read the runner again on a runner.reported event: the same generation is the same report. Absent before its first report."`
	Inventory  *queue.Inventory `json:"inventory,omitempty" doc:"What it can run at once, per class, as its runner reported it: turns is the machine's own default turns at once, folder_jobs its folder jobs, cpus its CPUs. capacity is what holds now: a value set on its row, else this turns. How many are used is counted by control (delegated). Absent before its first report, and from a runner of a build before 0.6.11."`
	Traits     []string         `json:"traits" doc:"Its yes-or-no qualities now, worked out from its report: OS_<GOOS>, ARCH_<GOARCH>, WALL_COPY when a runner before 0.8 can build a wall (no turn needs one), CLI_<NAME> for each CLI installed (NAME is the registry name in upper case) and CLI_<NAME>_LOGGED_IN for each whose login reads yes. A custom agent's row is named CUSTOM_<NAME>, and stands for CLI_<NAME>. Sorted. Empty while its report is not fresh: a trait is never read from a report too old to trust."`
	// Finishing: the runner said it was told to stop (queue.FinishingNow).
	Finishing *queue.Finishing `json:"finishing,omitempty" doc:"Set while its runner was asked to stop and finishes the turns it runs first, taking no new ones: agentbus up's built-in runner when up starts from another build, and agentbus runner -finish-within on SIGTERM, as at an upgrade. turns is how many it still runs. New turns for this machine wait, queued, and start on the runner that replaces it once those have ended; each such turn says so (wait_reason runner_finishing). The runner reports it, control only reads it. Absent when its runner reports nothing of it, and once it is offline."`
	// OlderProtocol: the refusal control keeps on the runner.
	OlderProtocol int `json:"older_protocol,omitempty" doc:"Set when its last call was refused for speaking an older runner protocol: this machine runs an older AgentBus, and takes no work until it is updated there. Its rows then read unknown with reason older_agentbus. Absent when it speaks control's."`
}

// RunnerWall is an older runner's last probe of its wall. No turn runs in one
// since 0.8, and a newer runner probes none.
type RunnerWall struct {
	Engine    string   `json:"engine" doc:"What builds the wall: srt (sandbox-runtime)."`
	Version   string   `json:"version,omitempty" doc:"The engine's version found there. Absent when it is not installed or did not say."`
	Levels    []string `json:"levels" doc:"The walls it could put around a turn: copy, the one there was. No turn needs one since 0.8."`
	Problem   string   `json:"problem,omitempty" doc:"Why it can build no wall, such as srt not installed, or a write outside the probe's wall not refused. Absent when the probe passed."`
	NoSockets bool     `json:"no_sockets,omitempty" doc:"True when its walls would close Unix sockets."`
}

// PendingMachine was a machine that waited for a person's approval. None waits
// since 0.8.1.
type PendingMachine struct{}

// RunnerProbe is one harness as one runner last probed it.
type RunnerProbe struct {
	Name     string `json:"name" doc:"The harness, such as claude."`
	Found    bool   `json:"found" doc:"The binary is on that runner's PATH."`
	Version  string `json:"version,omitempty" doc:"From <bin> --version there. Absent when not found or not shaped like a version."`
	SignedIn *bool  `json:"signed_in,omitempty" doc:"Login as a yes or no: true for yes, false for no, absent for unknown and ineligible. Kept beside login through 0.6.x; it goes in 0.7.0."`
	LoginReading
}

// LoginReading is one CLI's login on one runner, as control reads it now
// (queue.Runner.ReadCLI).
type LoginReading struct {
	Login  string     `json:"login" doc:"yes, no, ineligible or unknown: whether the CLI is logged in there, from its own status command, by its exit code alone unless the harness reads its output (agy usage), and no when a turn found that the login no longer works (ended). ineligible: logged in, with an account the vendor says is not eligible (agy only). unknown says reason. A turn is refused only on a known no or ineligible."`
	Ended  bool       `json:"ended,omitempty" doc:"True when login is no because a turn found that it no longer works, though the CLI still says it is logged in. It stands until the person logs in there again or the login works again. A turn that needs it ends failed before the CLI starts, saying how to log in, but for one at a time from 15 minutes after the last refusal, which starts to see whether the login works again."`
	Since  *time.Time `json:"since,omitempty" doc:"When login last took this value, by control's clock: when the report first said it, or when it went unknown because the report went stale or the machine was refused. Absent when control cannot say."`
	Reason string     `json:"reason,omitempty" doc:"Why login is unknown: not_reported (no report of this machine yet, or no row of this CLI in it), stale (its report is 3 probe intervals old), older_agentbus (the machine runs an older AgentBus; update it there), not_installed, no_status_command (the CLI has no offline status command), no_login (no access of the CLI uses its own login, as OpenCode on a key: there is nothing to sign in to, and a client shows no sign-in for it), or no_answer (its status command gave no clear answer). Absent for yes and no."`
}

// loginReading is rd for the API, and signed_in for the compat field.
func loginReading(rd queue.Reading) (LoginReading, *bool) {
	v := LoginReading{Login: string(rd.Login), Ended: rd.Ended, Reason: rd.Reason}
	if !rd.Since.IsZero() {
		t := rd.Since.UTC()
		v.Since = &t
	}
	var signedIn *bool
	switch rd.Login {
	case harness.LoginYes:
		t := true
		signedIn = &t
	case harness.LoginNo:
		f := false
		signedIn = &f
	}
	return v, signedIn
}

// RunnerDelegated is one runner's delegated turns.
type RunnerDelegated struct {
	AtOnce int `json:"at_once" doc:"How many delegated turns it runs at once: its capacity, the machine's turns at once."`
	Busy   int `json:"busy" doc:"How many delegated turns it has taken or runs now."`
	// Waiting: the delegated turns only this runner can take.
	Waiting int `json:"waiting" doc:"How many delegated turns wait for one of its places: those of a session on its machine. A first turn that names no machine may go to any runner, so it counts only in the list's own waiting."`
}

// Delegated is how delegated work stands across the runners.
type Delegated struct {
	Busy    int `json:"busy" doc:"Delegated turns taken or running now, on every runner."`
	Waiting int `json:"waiting" doc:"Delegated turns waiting for a place: queued, due, and not waiting for an earlier job of their own workspace. Each runner's own waiting counts those bound to it; this counts every one. For a key whose list leaves a machine out, busy and waiting are the sums of the rows it is shown."`
}

// RunnerList is the answer to GET /api/v0/runners.
type RunnerList struct {
	Runners []RunnerInfo     `json:"runners" doc:"Newest seen first, one per machine, by its machine id. A machine is listed once control knows its id: from the moment it joins, or for the runner of agentbus up from its first report. A machine that signs in again with the same data folder keeps its one row, with its turns at once and its sessions. A runner that stopped stays listed, offline, until the person removes it. A connector of a build before 0.5 is listed only while no runner reports its machine."`
	Pending []PendingMachine `json:"pending" doc:"Retired in 0.8.1 and always empty: no machine waits for approval. A machine joins with a code made ahead (POST /api/v0/runners/codes)."`
	// Delegated: turns agents start, in all ("5 busy, 2 waiting"). Each
	// machine's own limit is its capacity.
	Delegated Delegated `json:"delegated" doc:"Delegated turns (turns agents started, and the replies delivered into sessions agents started), counted apart from the person's own turns, which are not limited and start at once."`
	// Record: control's record, which control reports; each runner's own
	// machine facts are in its report.
	Record *store.RecordSize `json:"record" doc:"Control's record: its size on disk, how fast it grows, the free space on its disk, and a warning when that is low. Null when control cannot read it, and for a key whose list leaves a machine out."`
}

func (a *API) listRunners(w http.ResponseWriter, r *http.Request) {
	if !noBody(w, r) {
		return
	}
	list, del, whole, err := a.runnersFor(r, "listRunners")
	if err != nil {
		a.internal(w)
		return
	}
	out := RunnerList{Runners: list, Pending: []PendingMachine{}, Delegated: del}
	// The record is of every machine's work, so it is told beside every machine alone.
	if a.cfg.Store != nil && whole {
		// A size control cannot read leaves record null: the list of
		// runners still answers.
		if size, err := a.cfg.Store.Size(a.cfg.Now()); err == nil {
			out.Record = &size
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// getRunner serves GET /api/v0/runners/{id}: one runner's report, its row
// of GET /api/v0/runners.
func (a *API) getRunner(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	list, _, _, err := a.runnersFor(r, "getRunner")
	if err != nil {
		a.internal(w)
		return
	}
	for _, v := range list {
		if v.ID == id {
			writeJSON(w, http.StatusOK, v)
			return
		}
	}
	writeError(w, http.StatusNotFound, noMachine)
}

// runnerReports is every runner control knows, each its report as the
// caller may read it, newest seen first, and how delegated turns stand
// across them. It is the one source of GET /api/v0/runners, its rows at
// GET /api/v0/runners/{id}, and the views GET /api/v0/harnesses and GET
// /api/v0/folders. A turn that works in the folder as it is reads every folder; one that
// works in none reads none (agentLimits.machines).
func (a *API) runnerReports(r *http.Request) ([]RunnerInfo, Delegated, error) {
	if a.cfg.Queue == nil {
		return []RunnerInfo{}, Delegated{}, nil
	}
	all, err := a.cfg.Queue.MachineRows(queue.DefaultTeam)
	if err != nil {
		return nil, Delegated{}, err
	}
	return a.runnerViews(callerOf(r), all...)
}

// runnersFor are the rows of runnerReports that r's caller may do action, a read, with: each
// as its lines let it read that machine (readMachine). whole says that is every machine.
// Where one was left out, how turns stand is counted over the rows that are told.
func (a *API) runnersFor(r *http.Request, action string) (list []RunnerInfo, del Delegated, whole bool, err error) {
	all, del, err := a.runnerReports(r)
	c := callerOf(r)
	for _, v := range all {
		if c.keeps(action, c.readMachine(ids.MachineID(v.ID))) {
			list = append(list, v)
		}
	}
	if err == nil {
		err = c.failed()
	}
	whole = len(list) == len(all) && c.keeps(action, object{})
	if !whole {
		del = Delegated{}
		for _, v := range list {
			del.Busy, del.Waiting = del.Busy+v.Delegated.Busy, del.Waiting+v.Delegated.Waiting
		}
	}
	if list == nil {
		list = []RunnerInfo{}
	}
	return list, del, whole, err
}

// runnersThere are the rows of runnerReports that are there for r's caller, by action
// (machinesFor): what a request's words for a machine or a folder are looked up in.
func (a *API) runnersThere(r *http.Request, action string) ([]RunnerInfo, *machineView, error) {
	all, _, err := a.runnerReports(r)
	if err != nil {
		return nil, nil, err
	}
	c := callerOf(r)
	view, err := a.machinesFor(c, action)
	if err != nil {
		return nil, nil, err
	}
	return slices.DeleteFunc(all, func(v RunnerInfo) bool { return !view.has(v.ID) }), view, c.failed()
}

// runnerViews are runners as c may read them, and how delegated turns stand across all:
// the one place a machine's row is made for an answer, that of a change too.
func (a *API) runnerViews(c *caller, all ...queue.Runner) ([]RunnerInfo, Delegated, error) {
	list := make([]RunnerInfo, 0, len(all))
	count, err := a.cfg.Queue.Delegated(queue.DefaultTeam)
	if err != nil {
		return nil, Delegated{}, err
	}
	del := Delegated{Waiting: count.Waiting}
	for _, n := range count.Busy {
		del.Busy += n
	}
	now := a.cfg.Now()
	for _, rn := range all {
		v := a.withoutMachineHomes(runnerInfo(rn, now))
		v.Delegated = RunnerDelegated{AtOnce: rn.Capacity, Busy: count.Busy[rn.ID], Waiting: count.WaitingFor[rn.ID]}
		v.KeyID = rn.Key
		list = append(list, v)
	}
	if !a.seenBy(c).shows(&list, "listRunners") || c.failed() != nil {
		return nil, Delegated{}, errors.New("api: a machine cannot be read")
	}
	return list, del, nil
}

// withoutMachineHomes is v without the logins of the homes of agents made
// from 0.7.8 on whose turns use no login of the home's own (login machine
// or none): their homes hold none, and need none, so a row with a line
// to log one in would ask for what nothing uses.
func (a *API) withoutMachineHomes(v RunnerInfo) RunnerInfo {
	if a.cfg.Agents == nil || len(v.Logins) == 0 {
		return v
	}
	kept := make([]RunnerHomeLogin, 0, len(v.Logins))
	for _, l := range v.Logins {
		if ag, err := a.cfg.Agents.Get(l.Agent); err == nil && ag.Login != "" && ag.Login != harness.AgentLoginHome {
			continue
		}
		kept = append(kept, l)
	}
	if len(kept) == 0 {
		kept = nil
	}
	v.Logins = kept
	return v
}

// runnerInfo is rn as a person reads it, online when seen within
// queue.RunnerFresh of now.
func runnerInfo(rn queue.Runner, now time.Time) RunnerInfo {
	v := RunnerInfo{Viewed: viewOf(everyones{}), ID: rn.MachineID(), Machine: rn.MachineID(), Name: rn.Name, Role: "runner", Online: now.Sub(rn.Seen) <= queue.RunnerFresh,
		LastSeen: rn.LastSeen().UTC(), NeverConnected: rn.Never(now), NotRunning: rn.NotRunning(now), Enrolled: rn.Created.UTC(), Capacity: rn.Capacity, CapacitySet: rn.CapacitySet, Harnesses: []RunnerProbe{},
		Folders: rn.FolderRows(now), Generation: rn.Generation, Traits: rn.Traits(now), OlderProtocol: rn.Protocol}
	v.LabelsSet = append([]string{}, rn.SetLabels...)
	v.Labels = slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(rn.Labels), rn.SetLabels...))))
	if v.Labels == nil {
		v.Labels = []string{}
	}
	if !rn.Reported.IsZero() {
		t := rn.Reported.UTC()
		v.ReportedAt = &t
	}
	c := rn.Caps
	if c == nil {
		return v
	}
	if c.Role == queue.RoleConnector {
		v.Role = queue.RoleConnector
	}
	v.Finishing = rn.FinishingNow(now)
	v.OS, v.Arch, v.Version = c.OS, c.Arch, c.Version
	if c.Inventory != nil {
		// As the runner reported it: turns is its default; capacity is
		// what holds now, a person's value when one is set.
		inv := *c.Inventory
		v.Inventory = &inv
	}
	if c.Copies != nil {
		cp := *c.Copies
		v.Copies = &cp
	}
	for _, row := range c.CLIs {
		rd, signedIn := loginReading(rn.ReadCLI(row.Name, now))
		v.Harnesses = append(v.Harnesses, RunnerProbe{Name: row.Name, Found: row.Installed, Version: row.Version, SignedIn: signedIn, LoginReading: rd})
	}
	for _, l := range c.Logins {
		row, _ := rn.HomeLogin(l.Agent, l.Harness, now)
		hl := RunnerHomeLogin{HomeLogin: row}
		if reason, _ := rn.HomesState(now); reason != "" {
			hl.Reason = reason
		}
		if !rn.HomesReported.IsZero() {
			at := rn.HomesReported
			hl.ReportedAt = &at
		}
		v.Logins = append(v.Logins, hl)
	}
	if st := c.Storage; st != nil {
		cp := *st
		cp.Kinds = append([]queue.StorageKind{}, st.Kinds...)
		v.Storage = &cp
	}
	if c.Load != nil {
		cp := *c.Load
		v.Load = &cp
	}
	if w := c.Wall; w != nil {
		v.Wall = &RunnerWall{Engine: w.Engine, Version: w.Version, Levels: append([]string{}, w.Levels...), Problem: w.Problem, NoSockets: w.NoSockets}
	}
	return v
}

// JoinCodeRequest is the body of POST /api/v0/runners/codes, which may be left
// out.
type JoinCodeRequest struct {
	Machine string `json:"machine,omitempty" doc:"The one machine the code lets in, by its id (con_ and 16 hex digits): a machine of yours that control knows, listed or removed, and that joins again. Absent, the code adds one new machine, or takes back one of yours that was removed."`
}

// JoinCode is POST /api/v0/runners/codes's reply.
type JoinCode struct {
	Code string `json:"code" doc:"The join code, this once. It lets one machine join, once, for 10 minutes. Give it to agentbus join on standard input or in its environment, never on the command line."`
	// Command is what to run on the machine, when control knows its own
	// address (Config.URL).
	Command string `json:"command,omitempty" doc:"What to run on the machine, with control's address as it was started with -url, such as agentbus join https://control.example -code-stdin; then give it the code on standard input. Absent when control was given no -url: then run agentbus join with the address that machine opens control by."`
}

// noMachine is the answer for a machine that is not there, or that the caller may not know of.
const noMachine = "no machine by that id"

// POST /api/v0/runners/codes
func (a *API) newJoinCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var body JoinCodeRequest
	if r.ContentLength != 0 && !decodeObject(r, &body) || body.Machine != "" && !queue.ConnectorShape.MatchString(body.Machine) {
		writeError(w, http.StatusBadRequest, "the body, when sent, must be one JSON object with machine, a machine's id (con_ and 16 hex digits)")
		return
	}
	if a.cfg.Jobs == nil || a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, "this service keeps no job queue")
		return
	}
	if body.Machine != "" {
		// Whose the machine is, asked again as the code is used (queue.Join).
		const missing = noMachine + ": a new machine joins with a code that names none"
		c := callerOf(r)
		if !c.decideOr(a, w, question{do: "approveMachine", of: c.machine(ids.MachineID(body.Machine))}, missing) {
			return
		}
		known, err := a.cfg.Queue.MachineKnown(queue.DefaultTeam, body.Machine)
		if err != nil {
			a.internal(w)
			return
		}
		if !known {
			writeError(w, http.StatusNotFound, missing)
			return
		}
	}
	var code string
	err := a.withLive(r, func() error {
		code = a.cfg.Jobs.NewJoinCode(askedBy(r), body.Machine)
		return nil
	})
	if a.writeKeyEnded(w, r, err) {
		return
	}
	if err != nil {
		a.internal(w)
		return
	}
	out := JoinCode{Code: code}
	if a.cfg.URL != "" {
		out.Command = joinCommand(a.cfg.URL)
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/v0/runners/{id}/remove
func (a *API) removeRunner(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Jobs == nil {
		writeError(w, http.StatusNotFound, "this service keeps no job queue")
		return
	}
	err := a.cfg.Jobs.RemoveRunnerBy(id, askedBy(r))
	switch {
	case a.writeKeyEnded(w, r, err):
	case errors.Is(err, queue.ErrMachineRefused):
		a.machineRefused(w, r, "removeRunner", id)
	case errors.Is(err, queue.ErrNotFound):
		writeError(w, http.StatusNotFound, noMachine)
	case errors.Is(err, queue.ErrRunnerOnline):
		writeError(w, http.StatusConflict, "that runner is online: stop it on its machine first, then remove it a minute later")
	case err != nil:
		a.internal(w)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// machineRefused answers action on machine id that the door let pass and the write then
// refused, since the machine changed hands or was removed between: as the door does, of
// the machine as it is now.
func (a *API) machineRefused(w http.ResponseWriter, r *http.Request, action, id string) {
	c := callerOf(r)
	if c.decide(a, w, action, c.machine(ids.MachineID(id))) {
		// It changed hands again since.
		writeError(w, http.StatusConflict, "the machine changed hands as this was asked, so nothing changed: ask again")
	}
}

// TurnsAtOnce is the body of PUT /api/v0/runners/{id}/turns-at-once.
type TurnsAtOnce struct {
	TurnsAtOnce *int `json:"turns_at_once" doc:"How many delegated turns the machine runs at once, 1 to 64; null returns it to the default its runner reports."`
}

// PUT /api/v0/runners/{id}/turns-at-once
func (a *API) setTurnsAtOnce(w http.ResponseWriter, r *http.Request, id string) {
	var body map[string]json.RawMessage
	if !decodeObject(r, &body) {
		writeError(w, http.StatusBadRequest, turnsAtOnceBody)
		return
	}
	raw, ok := body["turns_at_once"]
	if !ok || len(body) != 1 {
		writeError(w, http.StatusBadRequest, turnsAtOnceBody)
		return
	}
	var n *int
	if string(raw) != "null" {
		var v int
		if json.Unmarshal(raw, &v) != nil || v < 1 || v > queue.MaxTurnsAtOnce {
			writeError(w, http.StatusBadRequest, turnsAtOnceBody)
			return
		}
		n = &v
	}
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, "this service keeps no job queue")
		return
	}
	rn, err := a.cfg.Queue.SetTurnsAtOnceBy(queue.DefaultTeam, id, n, askedBy(r))
	switch {
	case a.writeKeyEnded(w, r, err):
	case errors.Is(err, queue.ErrMachineRefused):
		a.machineRefused(w, r, "setTurnsAtOnce", id)
	case errors.Is(err, queue.ErrNotFound):
		writeError(w, http.StatusNotFound, noMachine)
	case err != nil:
		a.internal(w)
	default:
		a.writeRunner(w, r, rn)
	}
}

// writeRunner answers a change of rn with its row, as GET /api/v0/runners/{id} does.
func (a *API) writeRunner(w http.ResponseWriter, r *http.Request, rn queue.Runner) {
	list, _, err := a.runnerViews(callerOf(r), rn)
	if err != nil {
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, list[0])
}

// turnsAtOnceBody is the refusal of a body PUT /api/v0/runners/{id}/turns-at-once cannot take.
const turnsAtOnceBody = "the body must be one JSON object with turns_at_once, a whole number from 1 to 64, or null for the machine's default"

// PUT /api/v0/runners/{id}/labels/{label}
func (a *API) setMachineLabel(w http.ResponseWriter, r *http.Request, id string) {
	a.changeMachineLabel(w, r, id, false)
}

// DELETE /api/v0/runners/{id}/labels/{label}
func (a *API) removeMachineLabel(w http.ResponseWriter, r *http.Request, id string) {
	a.changeMachineLabel(w, r, id, true)
}

// changeMachineLabel sets the path's label on machine id, or removes it.
func (a *API) changeMachineLabel(w http.ResponseWriter, r *http.Request, id string, remove bool) {
	if !noBody(w, r) {
		return
	}
	label := r.PathValue("label")
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, "this service keeps no job queue")
		return
	}
	set, action := a.cfg.Queue.SetLabelBy, "setMachineLabel"
	if remove {
		set, action = a.cfg.Queue.RemoveLabelBy, "removeMachineLabel"
	}
	rn, err := set(queue.DefaultTeam, id, label, askedBy(r), actorOf(r))
	switch {
	case a.writeKeyEnded(w, r, err):
	case errors.Is(err, queue.ErrMachineRefused):
		a.machineRefused(w, r, action, id)
	case errors.Is(err, queue.ErrNotFound):
		writeError(w, http.StatusNotFound, noMachine)
	case errors.Is(err, queue.ErrLabelNotSet):
		a.labelNotSet(w, id, label)
	case errors.Is(err, queue.ErrTooManyLabels):
		writeError(w, http.StatusConflict, "the machine holds 64 labels set through the API: remove one first")
	case errors.Is(err, queue.ErrBadState):
		writeError(w, http.StatusBadRequest, labelShape)
	case err != nil:
		a.internal(w)
	default:
		a.writeRunner(w, r, rn)
	}
}

// labelNotSet refuses the removal of a label not set on machine id through
// the API, and says so when its runner's -labels gives it.
func (a *API) labelNotSet(w http.ResponseWriter, id, label string) {
	if rn, err := a.cfg.Queue.Machine(queue.DefaultTeam, id); err == nil && slices.Contains(rn.Labels, label) {
		writeError(w, http.StatusNotFound, "that label comes from the runner's -labels on the machine, not the API: change -labels there")
		return
	}
	writeError(w, http.StatusNotFound, "no label of that name is set on the machine through the API")
}

// labelShape is the refusal of a label of another shape.
const labelShape = "a label is a name, 1 to 64 of A-Z, a-z, 0-9 and . _ : -, starting with a letter or digit, optionally followed by @ and a version, 1 to 64 of A-Z, a-z, 0-9 and . + -, starting with a letter or digit, such as claude@2.1.358"
