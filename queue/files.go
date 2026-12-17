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

// AskFileBy makes a file job (KindFile): the runner of machine fetches the
// file bytes held in memory for this job, writes them into the session's own
// folder, and answers the stored path. Held in memory only and removed once
// read (DropFile).
func (q *Queue) AskFileBy(team, machine string, workspace ids.WorkspaceID, session, name, mediaType string, data []byte, by *By) (Job, error) {
	q.fileMu.Lock()
	defer q.fileMu.Unlock()
	q.forgetFilesLocked(q.now())
	if q.fileBytes+int64(len(data)) > MaxPendingFileBytes {
		return Job{}, ErrTooManyFileBytes
	}
	spec := Spec{
		Machine:       machine,
		FileWorkspace: workspace,
		FileSession:   session,
		FileName:      name,
		FileMediaType: mediaType,
	}
	links := Links{ApplyBy: by}
	job, _, err := q.createAt(team, KindFile, "", spec, links, nil, "", nil, nil, func(tx *sql.Tx) error {
		if err := live(tx, team, linkParents(links)); err != nil {
			return err
		}
		if workspace != "" {
			var closed sql.NullInt64
			err := tx.QueryRow(`SELECT closed FROM copies WHERE id = ? AND team = ?`, string(workspace), team).Scan(&closed)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if closed.Valid {
				return ErrSessionClosed
			}
		}
		return dropJobsTx(tx, team, KindFile, `cancel = ?`, 1)
	})
	if err != nil {
		return Job{}, err
	}
	if q.files == nil {
		q.files = map[string]pendingFile{}
	}
	q.files[job.ID] = pendingFile{data: data, mediaType: mediaType, made: q.now()}
	q.fileBytes += int64(len(data))
	return job, nil
}

// PendingFile is the uploaded bytes and media type held in memory for file
// job id, or false once dropped or expired.
func (q *Queue) PendingFile(id string) ([]byte, string, bool) {
	q.fileMu.Lock()
	defer q.fileMu.Unlock()
	f, ok := q.files[id]
	if !ok {
		return nil, "", false
	}
	return f.data, f.mediaType, true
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

// DropFile removes the file job id once ended, its in-memory payload, and
// what control holds of its answer: it is read once, and kept nowhere.
func (q *Queue) DropFile(team, id string) error {
	q.fileMu.Lock()
	if f, ok := q.files[id]; ok {
		q.fileBytes -= int64(len(f.data))
		delete(q.files, id)
	}
	q.fileMu.Unlock()
	q.shownMu.Lock()
	delete(q.shown, id)
	q.shownMu.Unlock()
	return q.dropJobs(team, KindFile, `id = ?`, id)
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
