package settings

// Remote is the store of a runner on another machine: the server's
// settings, read through the runner protocol (GET
// /api/v0/runner/settings) with the runner's own token, fresh for each
// turn. So a policy changed on the server, by the API or by hand, holds for
// the next turn on every runner, and a runner's own files are never read.
//
// A server that cannot be reached, or whose settings cannot be used, refuses
// the turn with that reason: no turn runs on a policy older than the
// server's, since a forbid rule just added must hold.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"
)

// RunnerSettings is the reply of GET /api/v0/runner/settings: what a runner
// needs to start a turn.
type RunnerSettings struct {
	Permissions         Policy  `json:"permissions" doc:"The policy, every value filled. Folders are as written: the runner reads ~ as its own home."`
	PermissionsVersion  Version `json:"permissions_version" doc:"The policy's version, as GET /api/v0/settings/permissions sends it in ETag."`
	Instructions        string  `json:"instructions" doc:"The text every turn gets, before {session} is filled in."`
	InstructionsVersion Version `json:"instructions_version" doc:"The instructions' version."`
	SettingsVersion     int64   `json:"settings_version" doc:"The settings version these were read at: it moves up by one with every change of the settings. A turn records it on its turn.started. 0 from a server before 0.5."`
	Budget              float64 `json:"budget,omitempty" doc:"The history budget own replay keeps a turn's history within, a share of the model's window: the policy's context.history_budget, sent on its own too so a runner older than 0.6.11 reads it. Absent from a server before 0.6.7: the runner takes the default, 0.4."`
}

// Remote reads the server's settings.
type Remote struct {
	// Server is the server's URL, such as http://192.168.1.10:8787.
	Server string
	// Local is the runner's own state folder: its files are still the ones
	// a turn may not edit.
	Local string
	// HTTP makes the calls. Nil is a client with a 10-second timeout.
	HTTP *http.Client

	mu            sync.Mutex
	runner, token string
}

// What a turn's refusal says when the server's settings cannot be had.
const (
	remoteWhere = "the server's settings"
	remoteFix   = "Check that the server is up and this runner can reach it, or fix the settings on the server"
	folderWhere = "the server's permissions, on this runner,"
	folderFix   = "Make the folder on this runner, or grant access through the folder-access apps on the server"
)

// Enrolled gives the store the runner's id and token, once it has them.
func (r *Remote) Enrolled(id, token string) {
	r.mu.Lock()
	r.runner, r.token = id, token
	r.mu.Unlock()
}

// Protected are the runner's own files in its state folder (Local).
func (r *Remote) Protected() []string { return protectedOf(r.Local, runnerFiles) }

// Policy is the server's policy.
func (r *Remote) Policy() (Policy, Version, error) {
	p, v, _, err := r.PolicyAt()
	return p, v, err
}

// PolicyAt is the server's policy and the settings version it was read at,
// from one reply.
func (r *Remote) PolicyAt() (Policy, Version, int64, error) {
	s, rev, err := r.fetchAt("permissions")
	if err != nil {
		return Policy{}, "", NoRevision, err
	}
	p := s.Permissions
	p.fill() // first: a retired value an older server sends reads as the one that holds now
	if err := p.Check(); err != nil {
		return Policy{}, "", NoRevision, &Error{Setting: "permissions", Where: remoteWhere, Why: "the server sent a policy this runner refuses: " + err.Error(), Fix: remoteFix}
	}
	p.where, p.fix = folderWhere, folderFix
	return p, s.PermissionsVersion, rev, nil
}

// Instructions are the server's instructions.
func (r *Remote) Instructions() (string, Version, error) {
	text, v, _, err := r.InstructionsAt()
	return text, v, err
}

// InstructionsAt are the server's instructions and the settings version
// they were read at, from one reply.
func (r *Remote) InstructionsAt() (string, Version, int64, error) {
	s, rev, err := r.fetchAt("instructions")
	if err != nil {
		return "", "", NoRevision, err
	}
	if err := CheckInstructions([]byte(s.Instructions)); err != nil {
		return "", "", NoRevision, &Error{Setting: "instructions", Where: remoteWhere, Why: "the server sent instructions this runner refuses: " + err.Error(), Fix: remoteFix}
	}
	return s.Instructions, s.InstructionsVersion, rev, nil
}

// Snapshot is the server's settings, from one read.
func (r *Remote) Snapshot() (Snapshot, error) {
	s, err := r.fetch("settings")
	if err != nil {
		return Snapshot{}, err
	}
	return FromRunner(s)
}

// Budget is the server's history budget, read fresh: a runner's own replay
// keeps each turn's history within the share the person set on the server.
// It reads budget, which every server since 0.6.7 sends (from 0.6.11 the
// policy's context.history_budget), so a runner reads the person's value from
// a server older than its own too. A server that sends none gives the
// default.
func (r *Remote) Budget() (float64, error) {
	s, err := r.fetch("settings")
	if err != nil {
		return 0, err
	}
	if s.Budget <= 0 || s.Budget > 1 {
		return DefaultHistoryBudget, nil
	}
	return s.Budget, nil
}

// SetPolicy is refused: a runner's settings are the server's.
func (r *Remote) SetPolicy(Policy, Version) (Policy, Version, error) {
	return Policy{}, "", ErrReadOnly
}

// ChangePolicy refuses as SetPolicy does, before reading anything: a PATCH
// on a runner answers as a PUT does.
func (r *Remote) ChangePolicy(Policy, Version) (Policy, Version, error) {
	return Policy{}, "", ErrReadOnly
}

// SetInstructions is refused: a runner's settings are the server's.
func (r *Remote) SetInstructions(string, Version) (Version, error) { return "", ErrReadOnly }

// fetch reads the snapshot. Its error is an *Error for setting.
func (r *Remote) fetch(setting string) (RunnerSettings, error) {
	s, _, err := r.fetchAt(setting)
	return s, err
}

// fetchAt is fetch with the settings version the server sent, or
// NoRevision when it sent none: a server before 0.5 leaves settings_version
// out, and its 0 is not a version.
func (r *Remote) fetchAt(setting string) (RunnerSettings, int64, error) {
	fail := func(why string) (RunnerSettings, int64, error) {
		return RunnerSettings{}, NoRevision, &Error{Setting: setting, Where: remoteWhere, Why: why, Fix: remoteFix}
	}
	r.mu.Lock()
	id, token := r.runner, r.token
	r.mu.Unlock()
	if id == "" {
		return fail("this runner has not enrolled with the server yet")
	}
	c := r.HTTP
	if c == nil {
		c = &http.Client{Timeout: 10 * time.Second}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.Server+"/api/v0/runner/settings", nil)
	if err != nil {
		return fail("the server's URL is not one this runner can call")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.Do(req)
	if err != nil {
		return fail("the server could not be reached")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fail("the server's reply could not be read")
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return fail("the server does not serve settings to runners (HTTP 404); run the same version of agentbus on the server")
	case http.StatusUnauthorized:
		return fail("the server refused this runner's token (HTTP 401)")
	default:
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return fail("the server says: " + e.Error)
		}
		return fail("the server answered HTTP " + http.StatusText(resp.StatusCode))
	}
	var s RunnerSettings
	var sent struct {
		SettingsVersion *int64 `json:"settings_version"`
	}
	if json.Unmarshal(b, &s) != nil || json.Unmarshal(b, &sent) != nil {
		return fail("the server's reply is not settings")
	}
	rev := NoRevision
	if sent.SettingsVersion != nil {
		rev = *sent.SettingsVersion
	}
	return s, rev, nil
}
