package main

// The integrations a build of main before 0.7.3 kept in integrations.json, in
// the folder integrations of the data folder. No release wrote that file. They
// go into jobs.db without their addresses, which are the package's in this
// release (package integration, store.go), and bound to no secret: that build let
// one be at another address, so its secret may have been meant for that one. It
// is set again once, and the one kept is sent nowhere. One made from no package
// comes in too: it takes no call, and removing it removes its secret and is in
// the record. One jobs.db keeps by then stays as jobs.db has it. Their adds are not told to
// the record again: that build recorded them itself. The file is only read, and
// jobs.db says which one was (queue.IntegrationsFileKey), so a second run, or a
// start, knows it.

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/staysup/agentbus/integration"
	"github.com/staysup/agentbus/queue"
)

// readIntegrations reads the file to bring into the jobs.db at jobs, if there is
// one it has not brought in; marked says that jobs.db may say so.
func (u *upgrade) readIntegrations(jobs string, marked bool) error {
	path := filepath.Join(u.home, queue.IntegrationsFilePath)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("the integrations could not be read, so nothing was changed: %w", err)
	}
	h := sha256.Sum256(b)
	sum := hex.EncodeToString(h[:])
	if marked {
		read, err := queue.IntegrationsFile(jobs)
		if err != nil || read == sum {
			return err
		}
	}
	var f struct {
		Integrations []integration.Row `json:"integrations"`
	}
	bad := json.Unmarshal(b, &f) != nil
	for _, r := range f.Integrations {
		bad = bad || r.Name == ""
	}
	if bad {
		return fmt.Errorf("%s holds no integrations this program can read, so nothing was changed. To start without them, move that file out of the data folder", path)
	}
	u.file, u.ints = sum, f.Integrations
	return nil
}

// writeIntegrations keeps them in tx, and answers what it did.
func (u *upgrade) writeIntegrations(tx *sql.Tx) (string, error) {
	if err := u.exec(tx, queue.IntegrationsSchema); err != nil {
		return "", err
	}
	brought, said := 0, ""
	for _, r := range u.ints {
		var has int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM integrations WHERE name = ?`, r.Name).Scan(&has); err != nil {
			return "", err
		}
		if has > 0 {
			said += fmt.Sprintf("jobs.db has the integration %s already: it stays as it is there.\n", r.Name)
			continue
		}
		switch {
		case r.From == nil:
			said += fmt.Sprintf("The integration %s was made from no package, so it is not ready. If you do not need it, remove it in AgentBus: its secret goes with it.\n", r.Name)
		case r.SecretVersion != "":
			said += fmt.Sprintf("Set the secret integration/%s again: it goes to the addresses of the package %s now.\n", r.Name, r.Name)
		}
		r.SecretVersion, r.Tools = "", nil
		data, err := json.Marshal(r)
		if err != nil {
			return "", err
		}
		if err := u.exec(tx, `INSERT INTO integrations (name, data, updated) VALUES (?, ?, ?)`, r.Name, string(data), u.now.UnixNano()); err != nil {
			return "", err
		}
		brought++
	}
	return fmt.Sprintf("Brought %d integrations from %s into jobs.db. The file stays, and nothing reads it any more.\n", brought, queue.IntegrationsFilePath) + said,
		u.exec(tx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, queue.IntegrationsFileKey, u.file)
}
