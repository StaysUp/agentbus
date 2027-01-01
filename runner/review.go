package runner

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/runner/checkout"
)

// review never changes at.folder: it is the scratch the session keeps.
// The checkout belongs only to this attempt and is a sibling of the
// scratch, so no turn can write it or read another attempt's checkout.
func (r *Runner) review(ctx context.Context, at *attempt) (*run.Review, func() error, *queue.Result) {
	sp := at.job.Spec
	if sp.Machine == "" || sp.Folder != "" || sp.FolderRef != "" || sp.Scratch == "" || sp.Scratch != sp.Session || sp.Repository == "" {
		return nil, nil, &queue.Result{Status: http.StatusConflict, Refused: "a review needs an agent with its own scratch on the repository's machine"}
	}
	repo, ok := r.folderPath("", sp.Repository, sp.Machine)
	if !ok {
		return nil, nil, &queue.Result{Status: http.StatusBadRequest, Refused: folderUnknown}
	}
	repo, err := filepath.EvalSymlinks(repo)
	if err != nil || within(r.cfg.Scratch, repo) {
		return nil, nil, &queue.Result{Status: http.StatusBadRequest, Refused: "review a registered repository outside the runner's scratch folders"}
	}
	setup, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-at.cancel:
		case <-at.stale:
		case <-setup.Done():
		}
		cancel()
	}()
	var project checkout.Project
	if h, ok := harness.Get(sp.Harness); ok {
		project.ConfigDir = h.Info().ConfigDir
	}
	dir, cleanup, err := project.New(setup, r.cfg.Scratch, repo, sp.Commit)
	if err != nil {
		return nil, nil, r.reviewFailure(at, err)
	}
	job := at.job.ID
	return &run.Review{Dir: dir, Source: repo, Scratch: at.folder, Ref: sp.Repository, Commit: sp.Commit, ProjectConfig: project.MayOverride}, func() error {
		if cleanup() != nil {
			r.cfg.Logf("review cleanup failed for job %s", job)
			return checkout.ErrCleanup
		}
		return nil
	}, nil
}

// Only the attempt's work goroutine owns the callback. Consume it before
// reporting a setup failure or stop, or after the turn's processes end.
func (at *attempt) releaseReview() {
	if release := at.reviewRelease; release != nil {
		at.reviewRelease = nil
		at.reviewCleanupFailed = release() != nil
	}
}

// A stale attempt or an expired stop wait can outlive its lease. Hand
// cleanup to the turn's completion without delaying the runner's shutdown.
// The callback logs any failure without touching the finished attempt.
// It returns true only when cleanup has passed to the background.
func (at *attempt) releaseReviewAfter(done <-chan struct{}) bool {
	if at.reviewRelease == nil {
		return false
	}
	select {
	case <-done:
		at.releaseReview()
		return false
	default:
		release := at.reviewRelease
		at.reviewRelease = nil
		go func() {
			<-done
			_ = release()
		}()
		return true
	}
}

// Report removal separately before setupStopped can replace a refusal
// or discard a stale attempt. Neither Git nor filesystem errors are public.
func (r *Runner) reviewFailure(at *attempt, err error) *queue.Result {
	msg := "the requested commit could not be checked out: check Git is installed and the commit exists in this local repository"
	if errors.Is(err, checkout.ErrCleanup) {
		at.reviewCleanupFailed = true
		r.cfg.Logf("review cleanup failed for job %s", at.job.ID)
	}
	return &queue.Result{Status: http.StatusBadRequest, Refused: msg, ReviewCleanupFailed: at.reviewCleanupFailed}
}
