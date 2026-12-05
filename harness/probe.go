package harness

// The probe: which harnesses a machine has, their versions, and whether each
// is logged in. A runner runs it on its own machine and reports the answer
// to its control plane (queue.Capabilities), which GET /api/v0/harnesses
// shows; control never runs an agent's program itself.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// ProbeTimeout bounds each --version or status command.
const ProbeTimeout = 5 * time.Second

// ProbeEvery is how often a runner probes again, unless control says
// otherwise when the runner joins (jobs.Enrolled.ProbeMS). It is more than
// ProbeWorst, so a probe always ends within the interval it began in.
const ProbeEvery = time.Minute

// probeWait is how long a probe command that ProbeTimeout stopped may take
// to let go of its output.
const probeWait = time.Second

// ProbeWorst is the longest one ProbeAll can take: every command of every
// runnable harness (--version, and its status command when it has one) run
// to its timeout, one after another.
func ProbeWorst() time.Duration {
	var n time.Duration
	for _, h := range registry {
		n++
		if len(h.Info().StatusArgs) > 0 {
			n++
		}
	}
	return n * (ProbeTimeout + probeWait)
}

// LoginState is whether a CLI is logged in on a machine, by its own offline
// status command: yes, no or unknown. There are three answers, never a
// guess: a CLI with no status command, or one whose command gave no clear
// answer, is unknown (Kubernetes reads a node condition as True, False or
// Unknown the same way).
type LoginState string

// The three logins.
const (
	LoginYes     LoginState = "yes"
	LoginNo      LoginState = "no"
	LoginUnknown LoginState = "unknown"
)

// Known says l is one of the three.
func (l LoginState) Known() bool { return l == LoginYes || l == LoginNo || l == LoginUnknown }

// Report is what one machine says of one CLI: one row of a runner's report.
// Name is a registry name, or CUSTOM_ and a name for a custom agent
// (queue.Capabilities.Check refuses any other).
type Report struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	// Login is set when Installed, and absent when not.
	Login LoginState `json:"login,omitempty"`
	// Models are the model names the harness's own cache (Info.ModelsCache)
	// held after the runner's latest turn of it, and ModelsAt when it was
	// read. None: no turn yet, or no cache.
	Models   []string   `json:"models,omitempty"`
	ModelsAt *time.Time `json:"models_at,omitempty"`
	// Account is the one-way key of the account its status command names
	// (AccountKey), when it said logged in and its entry lists the fields.
	// Plan usage is keyed by it. The status output itself never leaves the
	// probe.
	Account string `json:"account,omitempty"`
}

// ProbeAll probes every runnable harness, in registry order. lookPath finds a
// program on PATH; nil reports every harness as not found. environ is the
// environment the commands run with; nil is the process's own.
func ProbeAll(ctx context.Context, lookPath func(string) (string, error), environ func() []string) []Report {
	out := make([]Report, 0, len(registry))
	for _, h := range registry {
		out = append(out, Probe(ctx, h.Info(), lookPath, environ))
	}
	return out
}

// find is where lookPath finds info's program, and whether it does.
func find(info Info, lookPath func(string) (string, error)) (string, bool) {
	if info.Program != "" {
		fi, err := os.Stat(info.Program)
		return info.Program, err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
	}
	if lookPath == nil {
		return "", false
	}
	bin, err := lookPath(info.Name)
	return bin, err == nil
}

// Probe finds one harness's program and asks it its version and login
// status: its own offline status command, whose exit code is the answer, 0
// logged in and 1 not. Any other end, or no status command in the registry
// entry, is unknown. That command's output is discarded, since it can name
// the account. It never returns the path.
func Probe(ctx context.Context, info Info, lookPath func(string) (string, error), environ func() []string) Report {
	rep := Report{Name: info.Name}
	bin, ok := find(info, lookPath)
	if !ok {
		return rep
	}
	rep.Installed, rep.Login = true, LoginUnknown
	out, code := runProbe(ctx, environ, bin, "--version")
	if code == 0 {
		rep.Version = VersionToken(out)
	}
	if args := info.StatusArgs; len(args) > 0 {
		switch out, code := runProbe(ctx, environ, bin, args...); code {
		case 0:
			rep.Login = LoginYes
			rep.Account = AccountKey(info, out)
		case 1:
			rep.Login = LoginNo
		}
	}
	return rep
}

// runProbe runs bin with args, an empty stdin and environ, within
// ProbeTimeout. It returns at most 4 KiB of stdout and the exit code, or -1
// when the command did not end on its own.
func runProbe(ctx context.Context, environ func() []string, bin string, args ...string) (string, int) {
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	if environ != nil {
		cmd.Env = environ()
	}
	out := &capped{max: 4 << 10}
	cmd.Stdout = out
	cmd.WaitDelay = probeWait
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", -1
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
		return out.String(), 0
	case errors.As(err, &ee) && ee.Exited():
		return out.String(), ee.ExitCode()
	}
	return "", -1
}

var versionShape = regexp.MustCompile(`^v?([0-9]+\.[0-9]+(\.[0-9]+)?([-+][0-9A-Za-z.-]+)?)$`)

// VersionToken is the first word of out shaped like a version: "2.1.318" from
// "2.1.318 (Claude Code)", "0.164.0" from "codex-cli 0.164.0".
func VersionToken(out string) string {
	for _, f := range strings.Fields(out) {
		if m := versionShape.FindStringSubmatch(f); m != nil {
			return m[1]
		}
	}
	return ""
}

// capped keeps the first max bytes written to it.
type capped struct {
	bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); room > 0 {
		if len(p) > room {
			c.Buffer.Write(p[:room])
		} else {
			c.Buffer.Write(p)
		}
	}
	return len(p), nil
}
