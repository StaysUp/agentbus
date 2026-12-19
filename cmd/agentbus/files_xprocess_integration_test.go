//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// Cross-process session file upload: control (agentbus server) and a separate
// runner process (agentbus runner). Uploading an image to a session before its
// first turn writes it into the session's own files folder on the runner,
// keeps it out of the workspace diff, exposes the folder read-only in a Copy
// turn's wall, and removes it when the Copy workspace closes.
func TestXProcSessionFileUpload(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "readme.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wallLog := filepath.Join(t.TempDir(), "wall.log")
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: t.TempDir()}
	loginFake(t)
	addr := x.spawn(t, "server", []string{"server", "-listen", "127.0.0.1:0", "-replay=false"},
		append(ownEnv(t).Environ(), "AGENTBUS_HOME="+x.serverHome), reListening)
	x.base, x.tok = "http://"+addr, readToken(t, x.serverHome)
	machine, _ := spawnWallRunner(t, x, "far", folder, true, wallLog,
		`ABTEST_FAKE_STDOUT={"type":"result","session_id":"files","result":"saw image"}`)
	x.waitFolders(1)
	f := x.folders()[0]
	if f.Machine != machine {
		t.Fatalf("folder machine = %s, want %s", f.Machine, machine)
	}

	// Create a Copy workspace and session (no turn has run yet, so no copy exists).
	code, raw := x.post("/api/v0/workspaces", map[string]any{"machine": machine, "folder_ref": f.Ref, "mode": "copy"})
	var ws struct {
		Workspace string `json:"workspace"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ws) != nil {
		t.Fatalf("workspace: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": ws.Workspace})
	var ses struct {
		Session string `json:"session"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ses) != nil {
		t.Fatalf("session: %d %s", code, raw)
	}

	// Upload a PNG before Turn 1 starts.
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde")
	req, err := http.NewRequest(http.MethodPost, x.base+"/api/v0/sessions/"+ses.Session+"/files?name=bug.png", bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+x.tok)
	req.Header.Set("Content-Type", "image/png")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload status = %d, want 201", resp.StatusCode)
	}
	var uploaded queue.SessionFile
	if err := json.NewDecoder(resp.Body).Decode(&uploaded); err != nil {
		t.Fatal(err)
	}
	if uploaded.MediaType != "image/png" || uploaded.Size != int64(len(pngBytes)) || !strings.HasSuffix(uploaded.Name, "-bug.png") {
		t.Fatalf("unexpected upload response: %+v", uploaded)
	}
	// File exists on disk with exact bytes and mode 0600, and NOT inside the person's folder.
	diskBytes, err := os.ReadFile(uploaded.Path)
	if err != nil {
		t.Fatalf("uploaded file not readable at %s: %v", uploaded.Path, err)
	}
	if !bytes.Equal(diskBytes, pngBytes) {
		t.Fatalf("disk bytes mismatch")
	}
	if fi, err := os.Stat(uploaded.Path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v err = %v, want 0600", fi, err)
	}
	if strings.HasPrefix(uploaded.Path, folder) {
		t.Fatalf("uploaded file placed inside person's folder: %s", uploaded.Path)
	}

	// Create a second Copy workspace and upload an image there too, so we can
	// verify the first session's wall hides the other workspace's files dir.
	code, raw = x.post("/api/v0/workspaces", map[string]any{"machine": machine, "folder_ref": f.Ref, "mode": "copy"})
	var ws2 struct {
		Workspace string `json:"workspace"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ws2) != nil {
		t.Fatalf("workspace 2: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": ws2.Workspace})
	var ses2 struct {
		Session string `json:"session"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ses2) != nil {
		t.Fatalf("session 2: %d %s", code, raw)
	}
	req2, err := http.NewRequest(http.MethodPost, x.base+"/api/v0/sessions/"+ses2.Session+"/files?name=other.png", bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatal(err)
	}
	req2.Header.Set("Authorization", "Bearer "+x.tok)
	req2.Header.Set("Content-Type", "image/png")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("upload 2 status = %d, want 201", resp2.StatusCode)
	}
	var uploaded2 queue.SessionFile
	if err := json.NewDecoder(resp2.Body).Decode(&uploaded2); err != nil {
		t.Fatal(err)
	}
	otherFilesDir := filepath.Dir(uploaded2.Path)
	realOtherFilesDir := otherFilesDir
	if r, err := filepath.EvalSymlinks(otherFilesDir); err == nil {
		realOtherFilesDir = r
	}

	// Start a Copy turn whose prompt gives the agent the returned path.
	code, st := x.startTurnX(map[string]any{
		"session": ses.Session,
		"agent":   "claude",
		"prompt":  "Inspect the screenshot at " + uploaded.Path,
	})
	if code/100 != 2 {
		t.Fatalf("startTurn: %d %+v", code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")

	// Pre-Turn-1 uploaded file must survive Open retiring the absent copy.
	if afterTurn1, err := os.ReadFile(uploaded.Path); err != nil || !bytes.Equal(afterTurn1, pngBytes) {
		t.Fatalf("uploaded file missing after Turn 1 Open: err=%v len=%d", err, len(afterTurn1))
	}

	// The uploaded image must NOT appear in the turn's workspace changes.
	code, chRaw := x.get("/api/v0/turns/" + st.Turn + "/changes")
	if code != http.StatusOK {
		t.Fatalf("changes: %d %s", code, chRaw)
	}
	if strings.Contains(string(chRaw), uploaded.Name) {
		t.Fatalf("uploaded session file leaked into turn changes: %s", chRaw)
	}

	// The Copy turn's wall hides the runner's work/ folder whole in denyRead
	// and re-opens ONLY this session's files dir read-only in allowRead (never
	// in allowWrite), so sibling workspaces (existing or created later) stay hidden.
	wallRaw, err := os.ReadFile(wallLog)
	if err != nil {
		t.Fatalf("read wall log: %v", err)
	}
	filesDir := filepath.Dir(uploaded.Path)
	realFilesDir := filesDir
	if r, err := filepath.EvalSymlinks(filesDir); err == nil {
		realFilesDir = r
	}
	var wallSet struct {
		Dir      string `json:"dir"`
		Settings struct {
			Filesystem struct {
				AllowRead  []string `json:"allowRead"`
				AllowWrite []string `json:"allowWrite"`
				DenyRead   []string `json:"denyRead"`
			} `json:"filesystem"`
		} `json:"settings"`
	}
	// Find the turn's wall entry (skipping the runner's startup probe).
	foundWall := false
	for _, line := range strings.Split(strings.TrimSpace(string(wallRaw)), "\n") {
		var entry struct {
			Dir      string `json:"dir"`
			Settings struct {
				Filesystem struct {
					AllowRead  []string `json:"allowRead"`
					AllowWrite []string `json:"allowWrite"`
					DenyRead   []string `json:"denyRead"`
				} `json:"filesystem"`
			} `json:"settings"`
		}
		if strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &entry) == nil && strings.Contains(entry.Dir, ws.Workspace) {
			wallSet = entry
			foundWall = true
		}
	}
	if !foundWall {
		t.Fatalf("no turn wall settings logged in %s:\n%s", wallLog, wallRaw)
	}
	for _, w := range wallSet.Settings.Filesystem.AllowWrite {
		if w == filesDir || w == realFilesDir {
			t.Fatalf("session files dir %s must be read-only, found in allowWrite: %v", filesDir, wallSet.Settings.Filesystem.AllowWrite)
		}
	}
	ownOpened := false
	for _, a := range wallSet.Settings.Filesystem.AllowRead {
		if a == filesDir || a == realFilesDir {
			ownOpened = true
			break
		}
	}
	if !ownOpened {
		t.Fatalf("session files dir %s was NOT opened in allowRead: %v", realFilesDir, wallSet.Settings.Filesystem.AllowRead)
	}
	for _, d := range wallSet.Settings.Filesystem.DenyRead {
		if d == filesDir || d == realFilesDir {
			t.Fatalf("session files dir %s was directly listed in denyRead: %v", realFilesDir, wallSet.Settings.Filesystem.DenyRead)
		}
	}
	otherHidden := false
	for _, d := range wallSet.Settings.Filesystem.DenyRead {
		if d == otherFilesDir || d == realOtherFilesDir || strings.HasPrefix(realOtherFilesDir, d+string(filepath.Separator)) {
			otherHidden = true
			break
		}
	}
	if !otherHidden {
		t.Fatalf("other workspace's session files dir %s was NOT hidden in denyRead: %v", realOtherFilesDir, wallSet.Settings.Filesystem.DenyRead)
	}
	for _, a := range wallSet.Settings.Filesystem.AllowRead {
		if a == otherFilesDir || a == realOtherFilesDir || strings.HasPrefix(realOtherFilesDir, a+string(filepath.Separator)) {
			t.Fatalf("other workspace's session files dir %s was leaked into allowRead %s", realOtherFilesDir, a)
		}
	}

	// A third workspace created after ws's turn built its wall is ALSO hidden
	// (work/ is denied whole and only ws's own folders are in allowRead/allowWrite).
	code, raw = x.post("/api/v0/workspaces", map[string]any{"machine": machine, "folder_ref": f.Ref, "mode": "copy"})
	var ws3 struct {
		Workspace string `json:"workspace"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ws3) != nil {
		t.Fatalf("workspace 3: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": ws3.Workspace})
	var ses3 struct {
		Session string `json:"session"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ses3) != nil {
		t.Fatalf("session 3: %d %s", code, raw)
	}
	req3, err := http.NewRequest(http.MethodPost, x.base+"/api/v0/sessions/"+ses3.Session+"/files?name=late.png", bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatal(err)
	}
	req3.Header.Set("Authorization", "Bearer "+x.tok)
	req3.Header.Set("Content-Type", "image/png")
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusCreated {
		t.Fatalf("upload 3 status = %d, want 201", resp3.StatusCode)
	}
	var uploaded3 queue.SessionFile
	if err := json.NewDecoder(resp3.Body).Decode(&uploaded3); err != nil {
		t.Fatal(err)
	}
	lateFilesDir := filepath.Dir(uploaded3.Path)
	realLateFilesDir := lateFilesDir
	if r, err := filepath.EvalSymlinks(lateFilesDir); err == nil {
		realLateFilesDir = r
	}
	lateHidden := false
	for _, d := range wallSet.Settings.Filesystem.DenyRead {
		if d == lateFilesDir || d == realLateFilesDir || strings.HasPrefix(realLateFilesDir, d+string(filepath.Separator)) {
			lateHidden = true
			break
		}
	}
	if !lateHidden {
		t.Fatalf("late workspace's files dir %s was NOT hidden in denyRead: %v", realLateFilesDir, wallSet.Settings.Filesystem.DenyRead)
	}
	for _, a := range wallSet.Settings.Filesystem.AllowRead {
		if a == lateFilesDir || a == realLateFilesDir || strings.HasPrefix(realLateFilesDir, a+string(filepath.Separator)) {
			t.Fatalf("late workspace's files dir %s leaked into allowRead %s", realLateFilesDir, a)
		}
	}
	for _, w := range wallSet.Settings.Filesystem.AllowWrite {
		if w == lateFilesDir || w == realLateFilesDir || strings.HasPrefix(realLateFilesDir, w+string(filepath.Separator)) {
			t.Fatalf("late workspace's files dir %s fell under allowWrite %s", realLateFilesDir, w)
		}
	}

	// Discard changes (fake agent wrote made.txt) and close the workspace: uploaded files must be removed.
	code, raw = x.post("/api/v0/workspaces/"+ws.Workspace+"/discard", nil)
	if code/100 != 2 {
		t.Fatalf("discard: %d %s", code, raw)
	}
	waitFor(t, "discard recorded", func() bool {
		c, b := x.get("/api/v0/workspaces/" + ws.Workspace + "/changes")
		return c == 200 && !strings.Contains(string(b), "made.txt")
	})
	code, raw = x.post("/api/v0/workspaces/"+ws.Workspace+"/close", nil)
	if code/100 != 2 {
		t.Fatalf("close: %d %s", code, raw)
	}
	waitFor(t, "session files removed and workspace closed recorded", func() bool {
		if _, err := os.Stat(uploaded.Path); !os.IsNotExist(err) {
			return false
		}
		c, b := x.get("/api/v0/workspaces/" + ws.Workspace)
		if c != http.StatusOK {
			return false
		}
		var view struct {
			Closed *string `json:"closed"`
		}
		return json.Unmarshal(b, &view) == nil && view.Closed != nil
	})

	// After close (or put-away), uploading a new image before the next turn
	// succeeds (201), the next turn rebuilds the copy with the new image
	// exposed, and closing again removes it.
	reqReopen, err := http.NewRequest(http.MethodPost, x.base+"/api/v0/sessions/"+ses.Session+"/files?name=after-close.png", bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatal(err)
	}
	reqReopen.Header.Set("Authorization", "Bearer "+x.tok)
	reqReopen.Header.Set("Content-Type", "image/png")
	respReopen, err := http.DefaultClient.Do(reqReopen)
	if err != nil {
		t.Fatal(err)
	}
	defer respReopen.Body.Close()
	if respReopen.StatusCode != http.StatusCreated {
		t.Fatalf("upload after close status = %d, want 201", respReopen.StatusCode)
	}
	var uploadedAfter queue.SessionFile
	if err := json.NewDecoder(respReopen.Body).Decode(&uploadedAfter); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(uploadedAfter.Path); err != nil || !bytes.Equal(got, pngBytes) {
		t.Fatalf("uploaded file after close unreadable: err=%v len=%d", err, len(got))
	}
	code, st2 := x.startTurnX(map[string]any{
		"session": ses.Session,
		"agent":   "claude",
		"prompt":  "Inspect the follow-up screenshot at " + uploadedAfter.Path,
	})
	if code/100 != 2 {
		t.Fatalf("follow-up startTurn: %d %+v", code, st2)
	}
	x.waitTurnEnd(st2.Turn, "completed")
	// Post-close uploaded file must survive the follow-up turn's Open too.
	if afterTurn2, err := os.ReadFile(uploadedAfter.Path); err != nil || !bytes.Equal(afterTurn2, pngBytes) {
		t.Fatalf("follow-up uploaded file missing after reopen Turn 2 Open: err=%v len=%d", err, len(afterTurn2))
	}
	code, raw = x.post("/api/v0/workspaces/"+ws.Workspace+"/discard", nil)
	if code/100 != 2 {
		t.Fatalf("second discard: %d %s", code, raw)
	}
	waitFor(t, "second discard recorded", func() bool {
		c, b := x.get("/api/v0/workspaces/" + ws.Workspace + "/changes")
		return c == 200 && !strings.Contains(string(b), "made.txt")
	})
	code, raw = x.post("/api/v0/workspaces/"+ws.Workspace+"/close", nil)
	if code/100 != 2 {
		t.Fatalf("second close: %d %s", code, raw)
	}
	waitFor(t, "follow-up session file removed on second close", func() bool {
		_, err := os.Stat(uploadedAfter.Path)
		return os.IsNotExist(err)
	})
}

func TestXProcDirectWorkspaceRefusesFileUpload(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "readme.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wallLog := filepath.Join(t.TempDir(), "wall.log")
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: t.TempDir()}
	loginFake(t)
	addr := x.spawn(t, "server", []string{"server", "-listen", "127.0.0.1:0", "-replay=false"},
		append(ownEnv(t).Environ(), "AGENTBUS_HOME="+x.serverHome), reListening)
	x.base, x.tok = "http://"+addr, readToken(t, x.serverHome)
	machine, runnerHome := spawnWallRunner(t, x, "far", folder, true, wallLog,
		`ABTEST_FAKE_STDOUT={"type":"result","session_id":"direct-files","result":"saw image"}`)
	x.waitFolders(1)
	f := x.folders()[0]

	code, raw := x.post("/api/v0/workspaces", map[string]any{"machine": machine, "folder_ref": f.Ref, "mode": "direct"})
	var ws struct {
		Workspace string `json:"workspace"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ws) != nil {
		t.Fatalf("direct workspace: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": ws.Workspace})
	var ses struct {
		Session string `json:"session"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ses) != nil {
		t.Fatalf("direct session: %d %s", code, raw)
	}
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde")
	req, err := http.NewRequest(http.MethodPost, x.base+"/api/v0/sessions/"+ses.Session+"/files?name=direct.png", bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+x.tok)
	req.Header.Set("Content-Type", "image/png")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("direct upload status = %d, want 409", resp.StatusCode)
	}
	// Verify no .files directory was created in the runner's workdir.
	if _, err := os.Stat(filepath.Join(copiesIn(workOf(runnerHome)), ".files")); !os.IsNotExist(err) {
		t.Fatalf("expected no .files dir for refused Direct upload, stat err=%v", err)
	}
}
