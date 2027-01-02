package runner

// The bytes of an agent's files, from control (jobs/files.go). A turn's start
// asks for those its agent's home does not hold as control has them
// (homefiles.WriteFiles), which checks each against its hash. The home keeps them,
// so a file that did not change is not asked for again.

import (
	"context"
	"errors"
	"net/http"

	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/jobs"
)

// Why a turn did not start for a file of its agent's that did not come. Each
// follows "the agent's files could not be written: ".
var (
	errFileNotHad   = errors.New("control could not be read, so one of them did not come; check that the runner reaches control, then send it again")
	errFileNotWhole = errors.New("control's file store no longer holds one of them whole; GET each of them at /api/v0/agents/{id}/files/{path} to find it, save it again, then send this again")
)

// file is the bytes of the file of hash, which the attempt's start named. It
// waits for control as every read of a turn's setup does (await, forSetup). Each
// try has the time the file's size needs on a slow line (longer).
func (at *attempt) file(ctx context.Context, hash string) ([]byte, error) {
	r := at.r
	var size int64
	for _, f := range at.agent.Files {
		if f.Hash == hash {
			size = f.Size
		}
	}
	c := longer(r.client(), size)
	var b []byte
	var status int
	end := at.await(ctx, forSetup, func(ctx context.Context) verdict {
		var err error
		b = nil
		status, err = callLimit(ctx, c, at.path("file"), r.token, jobs.FileAsk{Number: at.a.Number, Hash: hash}, &b, nil, homefiles.MaxFileBytes+1)
		return verdictOf(status, err)
	})
	switch {
	case end == awaitHeard && status == http.StatusOK:
		return b, nil
	case end == awaitHeard && status == http.StatusGone:
		r.cfg.Logf("job %s file failed: %d", at.job.ID, status)
		return nil, errFileNotWhole
	}
	r.cfg.Logf("job %s file failed: %d", at.job.ID, status)
	return nil, errFileNotHad
}
