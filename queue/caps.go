package queue

// What a runner can do, and the folders it owns. A runner reports them at
// enroll and on its heartbeat; Take routes a job only to a runner that can
// run it. plans/IDENTITIES.md in the notes says who issues each id.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/staysup/agentbus/harness"
)

// Capabilities is what one runner reports of itself. Runners hold no
// secrets: which credential an agent uses is the control plane's business,
// so none is listed here.
type Capabilities struct {
	OS   string `json:"os,omitempty"`
	Arch string `json:"arch,omitempty"`
	// Isolation: the isolation backends the runner can use.
	Isolation []string `json:"isolation,omitempty"`
	// CLIs: one row per registry CLI (and, from 0.7.1, per custom agent,
	// named CUSTOM_ and its name): installed, its version, and whether it is
	// logged in. Nil until the runner's first probe has ended. Protocol 9
	// renamed harnesses to clis; a runner of 8 is refused before its body is
	// read (jobs.ProtocolVersion), so no old key is kept.
	CLIs []harness.Report `json:"clis,omitempty"`
	// Inventory is what the runner can run at once, per class (report.go).
	// Absent from a runner's enroll, before its first report.
	Inventory *Inventory `json:"inventory,omitempty"`
	// Connector: the id of the runner's machine (con_ and 16 hex digits), the
	// id of the folders it holds. A job that names it goes to this runner
	// only. Folders are those folders, at most MaxFolders. compat 0.6: drop
	// connector. A runner reports the id under this old key alone, because
	// control's runner-wire decode is strict and a control of a build before
	// 0.6 refuses an unknown field. Control reads it through MachineID.
	Connector string `json:"connector,omitempty"`
	// Machine is the id under its new key, which control prefers when present.
	// compat 0.6: drop connector. No runner sends it yet (it would break a
	// strict pre-0.6 control); it carries the id once pre-0.6 runners are no
	// longer served. Read through MachineID, never directly.
	Machine string       `json:"machine,omitempty"`
	Folders []FolderInfo `json:"folders,omitempty"`
	// Sandbox was a runner's report of the whole-agent wall, retired on
	// 2026-11-22 for each vendor's per-command sandbox. compat 0.6.5: drop
	// sandbox. A runner of a build before 0.6.5 still sends it, and the
	// runner-wire decode is strict, so control accepts the key and keeps
	// nothing of it (Retired).
	Sandbox Retired `json:"sandbox,omitzero" doc:"Retired in 0.6.5. A runner of an older build sends its report of the whole-agent wall here; control ignores it."`
	// Wall is the runner's last probe of the wall it can put around a turn's
	// processes (package wall, plans/DESIGN_one_wall.md). Nil until its
	// first wall probe ends, and from a runner of a build before 0.6.9, which
	// never takes a walled job (wallTake).
	Wall *WallReport `json:"wall,omitempty"`
	// Role was RoleConnector for a connector of a build before 0.5. A
	// runner stored with it is listed as such; none may report it now.
	Role string `json:"role,omitempty"`
}

// WallReport is what a runner's probe of its wall found. Levels are the
// walls it can build now: the levels its build knows, when the probe held a
// write outside the wall. Problem says why it can build none, in fixed
// wording; empty when the probe passed. NoSockets says its walls close Unix
// sockets (wall.Result.NoSockets).
type WallReport struct {
	Engine    string   `json:"engine"`
	Version   string   `json:"version,omitempty"`
	Levels    []string `json:"levels,omitempty"`
	Problem   string   `json:"problem,omitempty"`
	NoSockets bool     `json:"no_sockets,omitempty"`
}

// MachineID is the machine's id, read from the current key or, for a runner
// of a build before 0.6, the old one. compat 0.6: drop connector.
func (c *Capabilities) MachineID() string {
	if c.Machine != "" {
		return c.Machine
	}
	return c.Connector
}

// Retired is a key a runner of an older build still sends: a strict decode
// accepts it, nothing of it is read or kept, and it is never sent.
type Retired struct{}

// UnmarshalJSON reads nothing.
func (*Retired) UnmarshalJSON([]byte) error { return nil }

// IsZero is always true, so omitzero never sends the key.
func (Retired) IsZero() bool { return true }

// RoleConnector is the Capabilities.Role of a connector of a build before
// 0.5, when a machine's folders had a program of their own.
const RoleConnector = "connector"

// FolderInfo is one folder a runner holds, as control may know it: its
// reference and the last part of its path. The path itself stays on the
// runner's machine.
type FolderInfo struct {
	Ref  string `json:"ref"`
	Name string `json:"name"`
}

// MaxFolders bounds the folders one runner reports.
const MaxFolders = 1000

// Shapes of the ids a runner issues for its machine and its folders.
var (
	ConnectorShape = regexp.MustCompile(`^con_[0-9a-f]{16}$`)
	FolderRefShape = regexp.MustCompile(`^fld_[0-9a-f]{16}$`)
	labelShape     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)
)

// LabelOK says a label is 1 to 64 of A-Z, a-z, 0-9 and . _ : -, starting with a
// letter or digit.
func LabelOK(l string) bool { return labelShape.MatchString(l) }

// Check says what is wrong with c, or "".
func (c Capabilities) Check() string {
	mid := c.MachineID()
	if mid != "" && !ConnectorShape.MatchString(mid) {
		return "capabilities.machine must be con_ and 16 hex digits"
	}
	if c.Role != "" {
		return "agentbus connector was retired in 0.5: run agentbus runner on the folder's machine, with the same data folder"
	}
	if len(c.Folders) > MaxFolders || len(c.CLIs) > 64 || len(c.Isolation) > 16 || len(c.OS) > 32 || len(c.Arch) > 32 {
		return "capabilities lists too much"
	}
	if len(c.Folders) > 0 && mid == "" {
		return "capabilities.folders need capabilities.machine"
	}
	for _, f := range c.Folders {
		if !FolderRefShape.MatchString(f.Ref) || len(f.Name) > 255 {
			return "each folder needs ref fld_ and 16 hex digits, and a name of at most 255 bytes"
		}
	}
	if msg := checkCLIs(c.CLIs); msg != "" {
		return msg
	}
	if msg := c.Inventory.check(); msg != "" {
		return msg
	}
	for _, b := range c.Isolation {
		if len(b) > 32 {
			return "an isolation backend's name is at most 32 bytes"
		}
	}
	if w := c.Wall; w != nil {
		if len(w.Engine) > 32 || len(w.Version) > 64 || len(w.Problem) > 512 || len(w.Levels) > 16 {
			return "capabilities.wall lists too much"
		}
		for _, l := range w.Levels {
			if len(l) > 32 {
				return "a wall level's name is at most 32 bytes"
			}
		}
	}
	return ""
}

// RunnerFresh is how recently a runner must have been seen for its report
// to count when Take decides whether some runner has a job's harness.
const RunnerFresh = time.Minute

// harnessTake is Take's harness rule for a job j and runner r: a session's
// first job on a harness goes to a runner that reports it found. When no
// runner that could take the job (seen within RunnerFresh, on the job's
// machine, with every label it asks for) does, or this runner has not
// reported yet, any runner may take it, and its engine refuses it with how
// to install the program, as on one machine. A job of a known session goes
// to the session's runner whatever it reports.
const harnessTake = `(j.session IS NOT NULL AND EXISTS (SELECT 1 FROM copies s WHERE s.id = COALESCE(NULLIF(json_extract(j.spec, '$.workspace'), ''), j.session) AND s.team = j.team))
	OR COALESCE(json_extract(j.spec, '$.agent'), '') = ''
	OR json_extract(r.caps, '$.clis') IS NULL
	OR EXISTS (SELECT 1 FROM json_each(r.caps, '$.clis') h
		WHERE json_extract(h.value, '$.name') = json_extract(j.spec, '$.agent') AND json_extract(h.value, '$.installed'))
	OR NOT EXISTS (SELECT 1 FROM runners o, json_each(o.caps, '$.clis') h WHERE o.team = j.team AND o.seen >= ? AND o.removed IS NULL
		AND json_extract(h.value, '$.name') = json_extract(j.spec, '$.agent') AND json_extract(h.value, '$.installed')
		AND (COALESCE(json_extract(j.spec, '$.machine'), json_extract(j.spec, '$.connector'), '') = '' OR COALESCE(json_extract(j.spec, '$.machine'), json_extract(j.spec, '$.connector')) = COALESCE(json_extract(o.caps, '$.machine'), json_extract(o.caps, '$.connector')))
		AND NOT EXISTS (SELECT 1 FROM json_each(j.spec, '$.labels') l WHERE l.value NOT IN (SELECT value FROM json_each(o.labels))))`

// machineTake: a job that names a machine (spec.machine) goes to the runner
// on that machine and no other. A session runs on the machine that holds its
// folder. One exception keeps a session made before 0.5 going: a next job of
// a session another machine's runner already holds (its first turn was built
// there from a snapshot) stays with that runner. Folder jobs never take it:
// an apply is always the folder's own machine's.
// compat 0.6: drop connector. A job or a runner of a build before 0.6 names
// the machine under the old key, so each side reads machine then connector.
const machineTake = `COALESCE(json_extract(j.spec, '$.machine'), json_extract(j.spec, '$.connector'), '') = ''
	OR COALESCE(json_extract(j.spec, '$.machine'), json_extract(j.spec, '$.connector')) = COALESCE(json_extract(r.caps, '$.machine'), json_extract(r.caps, '$.connector'))
	OR (j.kind NOT IN ` + folderKinds + ` AND EXISTS (SELECT 1 FROM copies s WHERE s.id = COALESCE(NULLIF(json_extract(j.spec, '$.workspace'), ''), j.session) AND s.team = j.team AND s.runner = r.id))`

// folderKinds are the jobs a runner does to its machine's folders, not in a
// session's copy: they take a runner's folder places (Take), not its turn
// places, so an apply never waits behind running turns.
const folderKinds = `('apply','preview','folder','home')`

// FolderCapacity is how many folder jobs (folderKinds) one runner runs at
// once, besides its capacity of turns and reviews. Applies of one folder
// take turns (package connector).
const FolderCapacity = 4

// SpaceShape is a copy's id on its runner (isolation): a job id.
var SpaceShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// wallOf is the wall a job's turn runs in, from the job itself: every turn
// in a copy (an isolated copy, or a worktree) runs in the Sandbox wall when
// its workspace is a Sandbox one (spec.mode), else in the Copy wall, the
// same rule create stamps as spec.wall (WallOf). It is read from the
// workspace fields, never the stamp, so a job queued before the stamp
// existed (by a build before 0.6.9, then taken again after a lapsed attempt,
// or found again by an idempotent retry) needs the wall all the same (found
// in review 2026-11-28).
const wallOf = `(CASE WHEN j.kind = 'turn' AND (COALESCE(json_extract(j.spec, '$.isolate'), 0) != 0
	OR COALESCE(json_extract(j.spec, '$.repo'), '') != '' OR COALESCE(json_extract(j.spec, '$.repo_ref'), '') != '')
	THEN (CASE WHEN COALESCE(json_extract(j.spec, '$.mode'), '') = '` + ModeSandbox + `' THEN '` + WallSandbox + `' ELSE '` + WallCopy + `' END) ELSE '' END)`

// wallTake: a job whose turn runs in a wall (wallOf) goes to a runner whose
// last wall probe lists that level. When no runner that could take the job
// (seen within RunnerFresh, on the job's machine, with every label it asks
// for) lists it, a runner that reported a wall probe at all may take it, and
// refuses it with the probe's reason, so the turn ends failed with it. A
// runner that reported no probe (one of a build before 0.6.9, which does not
// know the field, or one whose first probe has not ended) never takes a
// walled job: it would run the turn without the wall. Its parameter is the
// freshness cut, as harnessTake's.
const wallTake = wallOf + ` = ''
	OR EXISTS (SELECT 1 FROM json_each(r.caps, '$.wall.levels') l WHERE l.value = ` + wallOf + `)
	OR (json_extract(r.caps, '$.wall') IS NOT NULL AND NOT EXISTS (SELECT 1 FROM runners o, json_each(o.caps, '$.wall.levels') l
		WHERE o.team = j.team AND o.seen >= ? AND o.removed IS NULL AND l.value = ` + wallOf + `
		AND (COALESCE(json_extract(j.spec, '$.machine'), json_extract(j.spec, '$.connector'), '') = '' OR COALESCE(json_extract(j.spec, '$.machine'), json_extract(j.spec, '$.connector')) = COALESCE(json_extract(o.caps, '$.machine'), json_extract(o.caps, '$.connector')))
		AND NOT EXISTS (SELECT 1 FROM json_each(j.spec, '$.labels') x WHERE x.value NOT IN (SELECT value FROM json_each(o.labels)))))`

// labelsTake: a job with labels goes only to a runner with every one.
const labelsTake = `NOT EXISTS (SELECT 1 FROM json_each(j.spec, '$.labels') l
	WHERE l.value NOT IN (SELECT value FROM json_each(r.labels)))`

// Folders is every folder the team's runners report, by runner, newest
// report first. A folder (its machine and reference) reported by two
// runners is listed once, from the one seen last. Equal paths on two
// machines have one reference, and are two folders.
func (q *Queue) Folders(team string) ([]RunnerFolder, error) {
	rows, err := q.db.Query(`SELECT id, caps FROM runners WHERE team = ? AND caps IS NOT NULL AND removed IS NULL ORDER BY seen DESC, id`, team)
	if err != nil {
		return nil, fmt.Errorf("queue: read runners: %w", err)
	}
	defer rows.Close()
	out := []RunnerFolder{}
	seen := map[string]bool{}
	for rows.Next() {
		var id string
		var raw sql.NullString
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, fmt.Errorf("queue: read runners: %w", err)
		}
		var c Capabilities
		if json.Unmarshal([]byte(raw.String), &c) != nil {
			continue
		}
		mid := c.MachineID()
		for _, f := range c.Folders {
			key := mid + "/" + f.Ref
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, RunnerFolder{Ref: f.Ref, Name: f.Name, Machine: mid, Runner: id})
		}
	}
	return out, rows.Err()
}

// RunnerFolder is one folder in Folders.
type RunnerFolder struct {
	Ref     string `json:"ref" doc:"The folder's reference: name it as folder_ref."`
	Name    string `json:"name" doc:"The last part of the folder's path, for a screen. The path stays on the folder's machine."`
	Machine string `json:"machine" doc:"The machine that holds the folder (con_ and 16 hex digits): a session in it names it as machine, and runs there."`
	Runner  string `json:"runner" doc:"The runner that reported it: the one on that machine."`
}

// MachineSeen says whether a runner on the machine of this id (one that
// reports it as its machine) asked for work within RunnerFresh. A
// connected one asks about once a second, so one not seen that long is
// gone: its folders' applies and checks wait for nothing.
// compat 0.6: drop connector. A runner of a build before 0.6 reports the id
// under the old key, so the match reads machine then connector.
func (q *Queue) MachineSeen(team, machine string) (bool, error) {
	var n int
	err := q.db.QueryRow(`SELECT COUNT(*) FROM runners WHERE team = ? AND seen >= ? AND removed IS NULL
		AND COALESCE(json_extract(caps, '$.role'), '') = '' AND COALESCE(json_extract(caps, '$.machine'), json_extract(caps, '$.connector')) = ?`,
		team, nanos(q.now().Add(-RunnerFresh)), machine).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("queue: read runners: %w", err)
	}
	return n > 0, nil
}

// Runners is every runner of the team not removed, newest seen first.
func (q *Queue) Runners(team string) ([]Runner, error) {
	rows, err := q.db.Query(`SELECT `+runnerCols+` FROM runners WHERE team = ? AND removed IS NULL ORDER BY seen DESC, id`, team)
	if err != nil {
		return nil, fmt.Errorf("queue: read runners: %w", err)
	}
	defer rows.Close()
	var out []Runner
	for rows.Next() {
		r, err := scanRunner(rows)
		if err != nil {
			return nil, fmt.Errorf("queue: read runners: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// addColumns adds the columns a queue made by an earlier build lacks:
// runners.caps, runners.removed, sessions.snapshot and jobs.turn. The first
// three start empty.
// jobs.turn is filled for the turn and review jobs made before it: the id of
// the attempt that started the turn, which was the turn's id then, or a new
// id for a job whose turn no runner has started.
func addColumns(db *sql.DB) error {
	for _, c := range []struct{ table, column, decl string }{
		{"runners", "caps", "TEXT"},
		{"runners", "removed", "INTEGER"},
		{"copies", "snapshot", "TEXT NOT NULL DEFAULT ''"},
		{"jobs", "turn", "TEXT"},
		{"ons", "idem_key", "TEXT NOT NULL DEFAULT ''"},
		{"ons", "chain", "TEXT"},
		{"attempts", "rules", "TEXT"},
		{"attempts", "settings", "TEXT"},
		{"ons", "asked", "INTEGER"},
		{"ons", "limits", "TEXT"},
		{"jobs", "tree", "TEXT"},
		{"jobs", "not_before", "INTEGER"},
		{"ons", "action", "TEXT"},
		{"ons", "cursor", "INTEGER"},
		{"ons", "filter", "TEXT"},
		{"ons", "report", "TEXT"},
		{"ons", "held", "TEXT"},
		{"runners", "generation", "INTEGER NOT NULL DEFAULT 0"},
		{"runners", "reported", "INTEGER"},
		{"runners", "probe_ms", "INTEGER NOT NULL DEFAULT 0"},
		{"runners", "since", "TEXT"},
		{"runners", "protocol", "INTEGER NOT NULL DEFAULT 0"},
		{"runners", "protocol_at", "INTEGER"},
		{"attempts", "own_login", "INTEGER"},
		// 0.6.11: turns at once, set on the machine's row (atonce.go). NULL is
		// the machine's default.
		{"runners", "at_once", "INTEGER"},
	} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.column).Scan(&n); err != nil {
			return fmt.Errorf("queue: read tables: %w", err)
		}
		if n > 0 {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.column + ` ` + c.decl); err != nil {
			return fmt.Errorf("queue: add %s.%s: %w", c.table, c.column, err)
		}
		if c.table == "ons" && c.column == "asked" {
			// An on made before 0.6.x said it counted as asked work by holding a
			// chain, a copy of its maker's tree; the flag replaces it.
			if _, err := db.Exec(`UPDATE ons SET asked = 1 WHERE chain IS NOT NULL`); err != nil {
				return fmt.Errorf("queue: add ons.asked: %w", err)
			}
		}
		if c.table == "jobs" && c.column == "tree" {
			// A turn job made before trees were recorded belongs to the tree its
			// chain names, or, for the person's own turn, its session's.
			if _, err := db.Exec(`UPDATE jobs SET tree = COALESCE(json_extract(links, '$.chain.root'), session)
				WHERE kind = 'turn' AND tree IS NULL`); err != nil {
				return fmt.Errorf("queue: fill jobs.tree: %w", err)
			}
		}
		if c.column == "turn" {
			// The attempt that started the turn named it then. Expiry clears
			// jobs.attempt, so the attempt is found by its turn.created.
			if _, err := db.Exec(`UPDATE jobs SET turn = COALESCE(
					(SELECT a.id FROM attempts a WHERE a.job = jobs.id AND EXISTS (SELECT 1 FROM attempt_events e
						WHERE e.attempt = a.id AND e.kind = 'turn.created') ORDER BY a.number DESC LIMIT 1),
					attempt, 't_' || lower(hex(randomblob(8))))
				WHERE turn IS NULL AND kind IN ('turn', 'review')`); err != nil {
				return fmt.Errorf("queue: fill jobs.turn: %w", err)
			}
		}
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS jobs_turn ON jobs(turn) WHERE turn IS NOT NULL`); err != nil {
		return fmt.Errorf("queue: index jobs.turn: %w", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS jobs_tree ON jobs(team, tree) WHERE tree IS NOT NULL`); err != nil {
		return fmt.Errorf("queue: index jobs.tree: %w", err)
	}
	// A workspace's jobs, by the workspace they run in (jobWorkspace): every
	// Get reads the workspace's head through it (workspaceOf), and without it
	// each read was a scan of every job's JSON (4 ms at 1,000 jobs, 870 of
	// them at a start). The queries name jobWorkspace itself, so SQLite
	// matches them to this index.
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS jobs_workspace ON jobs(team, (` + jobWorkspace + `), kind)`); err != nil {
		return fmt.Errorf("queue: index jobs by workspace: %w", err)
	}
	// One on per idempotency key (B15): added after the column exists, since a
	// fresh queue has it from the schema and an older one gets it from the ALTER
	// above. A partial index, so the empty key (an on with none) never collides.
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS ons_idem ON ons(team, idem_key) WHERE idem_key != ''`); err != nil {
		return fmt.Errorf("queue: index ons.idem_key: %w", err)
	}
	// B15: an on is deduped by its key only, so the pre-B15 one-on-per-subject
	// uniqueness is dropped — several ons may watch one turn. An older queue
	// that has the ons_subject index loses it here.
	if _, err := db.Exec(`DROP INDEX IF EXISTS ons_subject`); err != nil {
		return fmt.Errorf("queue: drop ons_subject: %w", err)
	}
	return nil
}

// SnapshotShape is a snapshot id: the hex SHA-256 of a checkpoint's root
// tree (package isolation).
var SnapshotShape = regexp.MustCompile(`^[0-9a-f]{64}$`)

// FolderIssuer is this machine's folders, as the control plane of agentbus
// up reaches them: package folders. It turns a path a request names
// into the reference the queue keeps, and says whether one folder is inside
// another, so a check that needs the path (a turn token's folder) runs where
// the folder is. agentbus server has none, and takes references only.
type FolderIssuer interface {
	Machine() string
	// Register keeps a path and answers its reference, by shape alone: a
	// folder a person typed is checked for existence only on its own machine,
	// through the folder job, so the control plane never reads a folder.
	Register(path string) (ref string, err error)
	Path(ref string) (string, bool)
	// Within says the folder at path is the folder ref or inside it, and
	// WithinRef the same of the folder child: on the folders' machine, once
	// every symbolic link is resolved.
	Within(path, ref string) bool
	WithinRef(child, ref string) bool
	// WithinDir says the same of two paths on the folders' machine.
	WithinDir(path, dir string) bool
}

// DisplayFolder is the person's folder path to keep on a workspace, or "" when
// the folder is on another machine or unknown here. The control plane holds no
// path of a session on another machine, so only a folder this machine owns
// (machine empty, or this machine's) gets its path. POST /api/v0/workspaces and
// the startup workspace migration both use it, so they record a folder one way.
func DisplayFolder(f FolderIssuer, ref, machine string) string {
	if f == nil || (machine != "" && machine != f.Machine()) {
		return ""
	}
	if p, ok := f.Path(ref); ok {
		return p
	}
	return ""
}

// ResolveFolders turns the paths spec names into references issued by f, and
// clears the paths, so only references are kept. A spec that names
// references keeps them. It answers what is wrong, or "".
func ResolveFolders(spec *Spec, f FolderIssuer) string {
	if spec.Folder == "" && spec.Repo == "" {
		if spec.FolderRef != "" || spec.RepoRef != "" {
			if (spec.FolderRef != "" && !FolderRefShape.MatchString(spec.FolderRef)) ||
				(spec.RepoRef != "" && !FolderRefShape.MatchString(spec.RepoRef)) {
				return "folder_ref and repo_ref are fld_ and 16 hex digits, from GET /api/v0/folders"
			}
			if spec.Machine == "" && f != nil {
				spec.Machine = f.Machine()
			}
			if !ConnectorShape.MatchString(spec.Machine) {
				return "a folder_ref needs machine, from GET /api/v0/folders"
			}
		}
		return ""
	}
	if spec.FolderRef != "" || spec.RepoRef != "" {
		return "name a folder by its path or by its reference, not both"
	}
	if f == nil {
		return "this server has no folders of its own: name folder_ref and machine from GET /api/v0/folders, which lists the folders its runners own"
	}
	for _, p := range []struct{ path, ref *string }{{&spec.Folder, &spec.FolderRef}, {&spec.Repo, &spec.RepoRef}} {
		if *p.path == "" {
			continue
		}
		ref, err := f.Register(*p.path)
		if err != nil {
			return "folder must be an absolute path, at most 4096 bytes"
		}
		*p.ref, *p.path = ref, ""
	}
	spec.Machine = f.Machine()
	return ""
}

// MigrateFolders rewrites every job whose spec still names a path, as a queue
// made before folder references holds them, to the references f issues: the
// paths go. It answers how many jobs it rewrote. agentbus up runs it at
// start; a server has no folders, and its runners register such a path
// when they take the job.
//
// The job's request hash is left as it was: a retry, after the upgrade, of
// a request made before it gets 409 rather than the first job.
func (q *Queue) MigrateFolders(f FolderIssuer) (int, error) {
	n := 0
	err := q.tx(func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id, spec FROM jobs WHERE COALESCE(json_extract(spec, '$.folder'), '') != ''
			OR COALESCE(json_extract(spec, '$.repo'), '') != ''`)
		if err != nil {
			return fmt.Errorf("queue: read jobs: %w", err)
		}
		type row struct{ id, spec string }
		var todo []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.spec); err != nil {
				rows.Close()
				return fmt.Errorf("queue: read jobs: %w", err)
			}
			todo = append(todo, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, r := range todo {
			var sp Spec
			if json.Unmarshal([]byte(r.spec), &sp) != nil {
				continue
			}
			if ResolveFolders(&sp, f) != "" {
				// A path the folders cannot keep stays, and its runner
				// refuses it as it would have.
				continue
			}
			sb, _ := json.Marshal(sp)
			if _, err := tx.Exec(`UPDATE jobs SET spec = ? WHERE id = ?`, string(sb), r.id); err != nil {
				return fmt.Errorf("queue: write job: %w", err)
			}
			n++
		}
		return nil
	})
	return n, err
}
