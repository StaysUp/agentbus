package queue

// Session file uploads: POST /api/v0/sessions/{id}/files asks the runner of
// the session's machine to write one image into the session's own folder
// (KindFile). Control never touches a folder and stores neither the image
// bytes nor the host path on disk: the bytes stay in control's memory only
// until the runner fetches them (or FolderWait passes), the runner's answer
// stays in control's memory only (splitShown), and the job is dropped once
// read (DropFile).

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/staysup/agentbus/ids"
)

// MaxSessionFileBytes bounds one uploaded session file (10 MiB).
// MaxPendingFileBytes bounds all in-flight uploads held in control's memory
// at once (64 MiB).
const (
	MaxSessionFileBytes = 10 << 20
	MaxPendingFileBytes = 64 << 20
)

// ErrTooManyFileBytes: control is already holding MaxPendingFileBytes of
// in-flight session file uploads.
var ErrTooManyFileBytes = errors.New("queue: too many session file uploads in flight")

// SessionFile is one file placed in a session's own folder on its machine.
type SessionFile struct {
	Path      string `json:"path" doc:"Absolute path of the file in the session's own folder on its machine. Include this path in a turn's prompt so the agent can read it."`
	Name      string `json:"name" doc:"The stored file name inside the session's folder."`
	Size      int64  `json:"size" doc:"File size in bytes."`
	MediaType string `json:"media_type" doc:"Validated image media type (image/png, image/jpeg, image/gif or image/webp)."`
}

// pendingFile is one uploaded file held in control's memory until its
// machine's runner fetches it, or FolderWait passes.
type pendingFile struct {
	data      []byte
	mediaType string
	made      time.Time
}

// FileSlot is a byte reservation against MaxPendingFileBytes held while an
// upload body is being read and its job is queued. Callers defer Release and
// pass the slot to AskFileWithSlot.
type FileSlot struct {
	q        *Queue
	reserved int64
	done     bool
}

// ReserveFile reserves n bytes against MaxPendingFileBytes before reading an
// upload body, reaping expired in-flight uploads first.
func (q *Queue) ReserveFile(n int64) (*FileSlot, error) {
	if n < 0 {
		n = 0
	}
	q.fileMu.Lock()
	defer q.fileMu.Unlock()
	q.forgetFilesLocked(q.now())
	if q.fileBytes+n > MaxPendingFileBytes {
		return nil, ErrTooManyFileBytes
	}
	q.fileBytes += n
	return &FileSlot{q: q, reserved: n}, nil
}

// Release returns any uncommitted bytes reserved by s back to the pool.
func (s *FileSlot) Release() {
	if s == nil {
		return
	}
	s.q.fileMu.Lock()
	defer s.q.fileMu.Unlock()
	if s.done {
		return
	}
	s.q.fileBytes -= s.reserved
	s.reserved = 0
	s.done = true
}

func (s *FileSlot) commit(key string, data []byte, mediaType string, now time.Time) error {
	s.q.fileMu.Lock()
	defer s.q.fileMu.Unlock()
	if s.done {
		return ErrTooManyFileBytes
	}
	actual := int64(len(data))
	if actual > s.reserved {
		s.q.forgetFilesLocked(now)
		if s.q.fileBytes+(actual-s.reserved) > MaxPendingFileBytes {
			return ErrTooManyFileBytes
		}
	}
	if s.q.files == nil {
		s.q.files = map[string]pendingFile{}
	}
	s.q.files[key] = pendingFile{data: data, mediaType: mediaType, made: now}
	s.q.fileBytes += actual - s.reserved
	s.reserved = 0
	s.done = true
	return nil
}

// AskFileBy makes a file job (KindFile): the runner of machine fetches the
// file bytes held in memory for this job, writes them into the session's own
// folder, and answers the stored path. Held in memory only and removed once
// read (DropFile).
func (q *Queue) AskFileBy(team, machine string, workspace ids.WorkspaceID, session, name, mediaType string, data []byte, by *By) (Job, error) {
	slot, err := q.ReserveFile(int64(len(data)))
	if err != nil {
		return Job{}, err
	}
	defer slot.Release()
	return q.AskFileWithSlot(slot, team, machine, workspace, session, name, mediaType, data, by)
}

// AskFileWithSlot is AskFileBy using a FileSlot reserved before reading the
// request body. The payload is placed in memory under a fresh ephemeral key
// before the SQLite transaction starts, so fileMu is never held across DB I/O
// and a runner that takes the job immediately always finds the bytes.
func (q *Queue) AskFileWithSlot(slot *FileSlot, team, machine string, workspace ids.WorkspaceID, session, name, mediaType string, data []byte, by *By) (Job, error) {
	if slot == nil {
		var err error
		slot, err = q.ReserveFile(int64(len(data)))
		if err != nil {
			return Job{}, err
		}
		defer slot.Release()
	}
	key := NewID("fil_")
	if err := slot.commit(key, data, mediaType, q.now()); err != nil {
		return Job{}, err
	}
	spec := Spec{
		Machine:       machine,
		FileWorkspace: workspace,
		FileSession:   session,
		FileName:      name,
		FileMediaType: mediaType,
		FileKey:       key,
	}
	links := Links{ApplyBy: by}
	job, _, err := q.createAt(team, KindFile, "", spec, links, nil, "", nil, nil, func(tx *sql.Tx) error {
		if err := live(tx, team, linkParents(links)); err != nil {
			return err
		}
		if workspace != "" {
			// Legacy CloseSession records (B14) still mark copies.closed.
			var closed sql.NullInt64
			err := tx.QueryRow(`SELECT closed FROM copies WHERE id = ? AND team = ?`, string(workspace), team).Scan(&closed)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if closed.Valid {
				return ErrSessionClosed
			}
			var closing int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM jobs
				WHERE team = ?
				  AND ((kind = 'close' AND state IN ('queued','taken','running'))
				    OR (kind = 'put_away' AND state IN ('taken','running')))
				  AND `+jobWorkspace+` = ?`, team, string(workspace)).Scan(&closing); err != nil {
				return err
			}
			if closing > 0 {
				return ErrSessionClosed
			}
			// End any waiting automatic put-away of this workspace as kept so
			// it cannot come due and delete the uploaded file before the next
			// turn reads it.
			res, _ := json.Marshal(Result{Kept: KeptUsed, OutcomeDue: true})
			now := nanos(q.now())
			if _, err := tx.Exec(`UPDATE jobs SET state = ?, result = ?, updated = ?, ended = ?
				WHERE team = ? AND kind = 'put_away' AND state = 'queued' AND `+jobWorkspace+` = ?`,
				Finished, string(res), now, now, team, string(workspace)); err != nil {
				return err
			}
		}
		return dropJobsTx(tx, team, KindFile, `cancel = ?`, 1)
	})
	if err != nil {
		q.dropFilePayload(key)
		return Job{}, err
	}
	return job, nil
}

// PendingFile is the uploaded bytes and media type held in memory for file
// key, or false once dropped or expired.
func (q *Queue) PendingFile(key string) ([]byte, string, bool) {
	q.fileMu.Lock()
	defer q.fileMu.Unlock()
	f, ok := q.files[key]
	if !ok {
		return nil, "", false
	}
	return f.data, f.mediaType, true
}

// FileClosedSince reports whether workspace ws has an in-flight close or
// put-away job, had one finish at or after since, or has copies.closed set.
func (q *Queue) FileClosedSince(team string, ws ids.WorkspaceID, since time.Time) (bool, error) {
	if ws == "" {
		return false, nil
	}
	// Legacy CloseSession records (B14) still mark copies.closed.
	var one int
	err := q.rd.QueryRow(`SELECT 1 FROM copies WHERE id = ? AND team = ? AND closed IS NOT NULL`, string(ws), team).Scan(&one)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	// decidePutAways and AskFileWithSlot write Result.Kept directly into the
	// result column when a put-away keeps its copy without removing files.
	err = q.rd.QueryRow(`SELECT 1 FROM jobs
		WHERE team = ?
		  AND `+jobWorkspace+` = ?
		  AND ((kind = 'close' AND state IN ('queued','taken','running'))
		    OR (kind = 'put_away' AND state IN ('taken','running'))
		    OR (kind IN ('close','put_away') AND state = 'finished' AND ended >= ? AND COALESCE(json_extract(result, '$.kept'), '') = ''))
		LIMIT 1`, team, string(ws), nanos(since)).Scan(&one)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return false, err
}

// FileShown is what file job id answered. ok is false once control no longer
// holds it (FolderKeep passed, or control restarted), or the job answered no
// file.
func (q *Queue) FileShown(id string) (*SessionFile, bool) {
	q.shownMu.Lock()
	defer q.shownMu.Unlock()
	s, ok := q.shown[id]
	return s.file, ok && s.file != nil
}

// DropFile removes the file job id once ended, its in-memory payload keyed by
// fileKey, and what control holds of its answer: it is read once, and kept
// nowhere.
func (q *Queue) DropFile(team, id, fileKey string) error {
	q.dropFilePayload(fileKey)
	q.shownMu.Lock()
	delete(q.shown, id)
	q.shownMu.Unlock()
	return q.dropJobs(team, KindFile, `id = ?`, id)
}

func (q *Queue) dropFilePayload(key string) {
	if key == "" {
		return
	}
	q.fileMu.Lock()
	if f, ok := q.files[key]; ok {
		q.fileBytes -= int64(len(f.data))
		delete(q.files, key)
	}
	q.fileMu.Unlock()
}

func (q *Queue) forgetFiles(now time.Time) {
	q.fileMu.Lock()
	defer q.fileMu.Unlock()
	q.forgetFilesLocked(now)
}

func (q *Queue) forgetFilesLocked(now time.Time) {
	for id, f := range q.files {
		if now.Sub(f.made) > FolderWait {
			q.fileBytes -= int64(len(f.data))
			delete(q.files, id)
		}
	}
}
