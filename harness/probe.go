package harness

// The probe: which harnesses a machine has, their versions, and whether each
// is logged in. A runner runs it on its own machine and reports the answer
// to its control plane (queue.Capabilities), which GET /api/v0/harnesses
// shows; control never runs an agent's program itself.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ProbeTimeout bounds each --version command, and each status command whose
// entry sets no StatusTimeout.
const ProbeTimeout = 5 * time.Second

// ModelProbeTimeout bounds one harness-native model catalog refresh. A slow
// vendor is retried on the next machine probe rather than holding the runner's
// whole capability report open.
const ModelProbeTimeout = time.Second

// ModelOutputMax bounds stdout from one model catalog command.
const ModelOutputMax = 16 << 20

// MaxReportedModels bounds the number of exact IDs one runner reports.
const MaxReportedModels = 500

// ProbeEvery is how often a runner probes again, unless control says
// otherwise when the runner joins (jobs.Enrolled.ProbeMS). It is more than
// ProbeWorst, so a probe always ends within the interval it began in.
const ProbeEvery = time.Minute

// probeWait is how long a probe command that ProbeTimeout stopped may take
// to let go of its output.
const probeWait = time.Second

// ProbeWorst is the longest one ProbeAll can take: every command of every
// runnable harness (--version, status and any configured model command)
// run to their timeout, one after another.
func ProbeWorst() time.Duration {
	var n time.Duration
	for _, h := range registry {
		n += ProbeTimeout + probeWait
		info := h.Info()
		if len(info.StatusArgs) > 0 {
			n += statusTimeout(info) + probeWait
		}
		if len(info.ModelsArgs) > 0 {
			n += ModelProbeTimeout + probeWait
		}
	}
	return n
}

// statusTimeout bounds info's status command: its own StatusTimeout, or
// ProbeTimeout.
func statusTimeout(info Info) time.Duration {
	if info.StatusTimeout > 0 {
		return info.StatusTimeout
	}
	return ProbeTimeout
}

// LoginState is whether a CLI is logged in on a machine, by its own status
// command: yes, no, ineligible or unknown. Never a guess: a CLI with no
// status command, or one whose command gave no clear answer, is unknown
// (Kubernetes reads a node condition as True, False or Unknown the same
// way). Ineligible is a login the vendor refuses to serve (Info.ReadStatus
// says it; only a harness whose status command tells it apart gives it).
type LoginState string

// The logins.
const (
	LoginYes        LoginState = "yes"
	LoginNo         LoginState = "no"
	LoginIneligible LoginState = "ineligible"
	LoginUnknown    LoginState = "unknown"
)

// Known says l is one of the four.
func (l LoginState) Known() bool {
	return l == LoginYes || l == LoginNo || l == LoginIneligible || l == LoginUnknown
}

// StatusOutput is what a status command gave: at most StatusStdoutMax of
// stdout and 4 KiB of stderr, and its exit code, -1 when it did not end on its own within its timeout.
type StatusOutput struct {
	Stdout, Stderr string
	Code           int
}

// StatusReading is what Info.ReadStatus read from a status command: the
// login, and on a login of yes the plan usage it printed, if any.
type StatusReading struct {
	Login LoginState
	Plan  []PlanReading
}

// PlanReading is one window of a harness's plan as its status command
// printed it, on a runner's report row (Report.Plan). Control records it
// as a plan.usage of the runner.
type PlanReading struct {
	// Window is the vendor's name for the window, as the gateway names the
	// same window read from a model call.
	Window        string     `json:"window"`
	WindowMinutes int        `json:"window_minutes,omitempty"`
	UsedPercent   float64    `json:"used_percent"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
	// ReadAt is when the runner last took the reading as new: when it
	// changed, or when the one before was PlanRefresh old (the runner sets
	// it). Control records each ReadAt once.
	ReadAt time.Time `json:"read_at"`
}

// MaxPlanReadings is how many plan readings one report row may carry.
const MaxPlanReadings = 16

var planWindowShape = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// PlanReadingOK says p is a reading a report row may carry, but for its
// ReadAt, which the runner sets: a window name of A-Z, a-z, 0-9, _, . or -
// (at most 64), used 0 to 1000 percent, and a length of at most a year.
func PlanReadingOK(p PlanReading) bool {
	return planWindowShape.MatchString(p.Window) && !math.IsNaN(p.UsedPercent) && p.UsedPercent >= 0 && p.UsedPercent <= 1000 &&
		p.WindowMinutes >= 0 && p.WindowMinutes <= 366*24*60
}

// cleanPlan is ps as a report row may carry them: each PlanReadingOK, the
// first of each window, at most MaxPlanReadings. So a status command that
// printed one window twice, or an odd value, costs that reading, never the
// runner's whole report.
func cleanPlan(ps []PlanReading) []PlanReading {
	var out []PlanReading
	seen := map[string]bool{}
	for _, p := range ps {
		if len(out) == MaxPlanReadings {
			break
		}
		if PlanReadingOK(p) && !seen[p.Window] {
			seen[p.Window] = true
			out = append(out, p)
		}
	}
	return out
}

// PlanRefresh is how long a plan reading that has not changed goes without
// a new ReadAt, so the record says how recent it is (the gateway's rule for
// readings of model calls, gateway/plan.go).
const PlanRefresh = 10 * time.Minute

// Report is what one machine says of one CLI: one row of a runner's report.
// Name is a registry name, or CUSTOM_ and a name for a custom agent
// (queue.Capabilities.Check refuses any other).
type Report struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	// Login is set when Installed, and absent when not.
	Login LoginState `json:"login,omitempty"`
	// Models are exact model IDs from the harness's own cache or native
	// account catalog. Only validated IDs cross to control: command output,
	// prompt templates, instructions and account details do not. ModelsAt is
	// when the runner read the list. None: no catalog yet or not installed.
	Models   []string   `json:"models,omitempty"`
	ModelsAt *time.Time `json:"models_at,omitempty"`
	// Account is the one-way key of the account its status command names
	// (AccountKey), when it said logged in and its entry lists the fields.
	// Plan usage is keyed by it. The status output itself never leaves the
	// probe.
	Account string `json:"account,omitempty"`
	// Plan is the plan usage its status command printed (Info.ReadStatus),
	// on a row whose login is yes. ReadAt is zero as the probe returns it;
	// the runner sets it.
	Plan []PlanReading `json:"plan,omitempty"`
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
// status: its own status command, whose exit code is the answer, 0 logged
// in and 1 not, unless its entry reads the answer itself (Info.ReadStatus).
// Any other end, or no status command in the registry entry, is unknown.
// That command's output is discarded but for what the entry reads from it,
// since it can name the account. It never returns the path.
func Probe(ctx context.Context, info Info, lookPath func(string) (string, error), environ func() []string) Report {
	rep := Report{Name: info.Name}
	bin, ok := find(info, lookPath)
	if !ok {
		return rep
	}
	rep.Installed, rep.Login = true, LoginUnknown
	rep.Version = ProgramVersion(ctx, environ, bin)
	if args := info.StatusArgs; len(args) > 0 {
		st := runProbe(ctx, environ, statusTimeout(info), StatusStdoutMax, bin, args...)
		read := exitStatus
		if info.ReadStatus != nil {
			read = info.ReadStatus
		}
		got := read(st)
		if got.Login.Known() {
			rep.Login = got.Login
		}
		if rep.Login == LoginYes {
			rep.Account = AccountKey(info, st.Stdout)
			rep.Plan = cleanPlan(got.Plan)
		}
	}
	// Read a native subscription catalog on the same machine as the harness
	// and its sign-in. If the status command clearly says signed out, an empty
	// catalog with a new timestamp clears any older list from this runner.
	if len(info.ModelsArgs) > 0 && (info.ReadModels != nil || info.ReadModelsStream != nil) {
		if rep.Login == LoginNo || rep.Login == LoginIneligible {
			rep.Models = []string{}
			at := time.Now().UTC()
			rep.ModelsAt = &at
		} else {
			var ids []string
			var ok bool
			if info.ReadModelsStream != nil {
				ids, ok = runModelStreamProbe(ctx, environ, bin, info.ReadModelsStream, info.ModelsArgs...)
			} else {
				out := runProbe(ctx, environ, ModelProbeTimeout, ModelOutputMax, bin, info.ModelsArgs...)
				if out.Code == 0 {
					ids, ok = info.ReadModels([]byte(out.Stdout)), true
				}
			}
			if ok {
				rep.Models = cleanModelIDs(ids)
				at := time.Now().UTC()
				rep.ModelsAt = &at
			}
		}
	}
	return rep
}

// cleanModelIDs is the only data allowed from a harness model command into a
// shared runner report: bounded, validated and de-duplicated exact IDs.
func cleanModelIDs(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, min(len(ids), MaxReportedModels))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if !modelIDShape.MatchString(id) || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
		if len(out) == MaxReportedModels {
			break
		}
	}
	return out
}

func runModelStreamProbe(ctx context.Context, environ func() []string, bin string, parse func(io.Reader) ([]string, error), args ...string) ([]string, bool) {
	ctx, cancel := context.WithTimeout(ctx, ModelProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = probeWait
	if environ != nil {
		cmd.Env = environ()
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false
	}
	if err := cmd.Start(); err != nil {
		return nil, false
	}
	limited := &io.LimitedReader{R: stdout, N: ModelOutputMax}
	ids, parseErr := parse(limited)
	// Drain the remaining bounded output before Wait, even when the decoder
	// stops after the JSON value. This avoids blocking the child on a full
	// stdout pipe. Anything beyond the cap is rejected.
	_, drainErr := io.Copy(io.Discard, limited)
	waitErr := cmd.Wait()
	if ctx.Err() != nil || waitErr != nil || parseErr != nil || drainErr != nil || limited.N == 0 {
		return nil, false
	}
	return cleanModelIDs(ids), true
}

// exitStatus reads a status command by its exit code alone: 0 logged in, 1
// not, anything else unknown.
func exitStatus(o StatusOutput) StatusReading {
	switch o.Code {
	case 0:
		return StatusReading{Login: LoginYes}
	case 1:
		return StatusReading{Login: LoginNo}
	}
	return StatusReading{Login: LoginUnknown}
}

// StatusStdoutMax is how much of a status command's stdout the probe keeps:
// enough for a JSON reply of many quota groups (agy usage --json printed
// 924 bytes for one, agy 1.5.25), which a cut would leave unreadable.
const StatusStdoutMax = 64 << 10

// runProbe runs bin with args, an empty stdin and environ, within timeout.
// It returns at most maxOut bytes of stdout and 4 KiB of stderr and the exit
// code, or no output and -1 when the command did not end on its own.
func runProbe(ctx context.Context, environ func() []string, timeout time.Duration, maxOut int, bin string, args ...string) StatusOutput {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	if environ != nil {
		cmd.Env = environ()
	}
	out, errOut := &capped{max: maxOut}, &capped{max: 4 << 10}
	cmd.Stdout, cmd.Stderr = out, errOut
	cmd.WaitDelay = probeWait
	err := cmd.Run()
	if ctx.Err() != nil {
		return StatusOutput{Code: -1}
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
		return StatusOutput{Stdout: out.String(), Stderr: errOut.String()}
	case errors.As(err, &ee) && ee.Exited():
		return StatusOutput{Stdout: out.String(), Stderr: errOut.String(), Code: ee.ExitCode()}
	}
	return StatusOutput{Code: -1}
}

// ProgramVersion asks the program at bin its version, as a probe does:
// bin --version, within ProbeTimeout. "" when it gave none.
func ProgramVersion(ctx context.Context, environ func() []string, bin string) string {
	v := runProbe(ctx, environ, ProbeTimeout, 4<<10, bin, "--version")
	if v.Code != 0 {
		return ""
	}
	return VersionToken(v.Stdout)
}

// TooOld says version, a program's own answer (VersionToken), is older than
// the oldest a turn of info runs on. A version that cannot be read is not
// too old: nothing is refused on a guess. A preview build numbered 0.0.0
// and its channel says no version either: OpenCode numbers a build off its
// latest channel 0.0.0-<channel>-<n>, such as 0.0.0-beta-19507 and
// 0.0.0-dev-1439 on npm, and its own installer's --version example is
// 0.0.0-beta-17236 (packages/script/src/index.ts, read 2026-12-13).
func TooOld(info Info, version string) bool {
	if strings.HasPrefix(version, "0.0.0-") {
		return false
	}
	major, _, _ := strings.Cut(version, ".")
	n, err := strconv.Atoi(major)
	return info.Oldest > 0 && err == nil && n < info.Oldest
}

var (
	versionShape = regexp.MustCompile(`^v?([0-9]+\.[0-9]+(\.[0-9]+)?([-+][0-9A-Za-z.-]+)?)$`)
	// Shared runner reports carry exact IDs only, not arbitrary CLI output.
	modelIDShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,199}$`)
)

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

// capped keeps the first max bytes written to it. The buffer is a field,
// not embedded: an embedded bytes.Buffer's ReadFrom is what io.Copy (and so
// os/exec) calls, which skipped Write and kept all the output.
type capped struct {
	buf bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func (c *capped) String() string { return c.buf.String() }

// ProbeHome asks info's status command whether the agent home home holds a
// login of the tool's own (Info.HomeLogin): the command runs with the
// tool's switch at the home (HomeSwitch), every other credential source
// pinned (HomeLoginEnv), and its Pin, read as Probe reads it.
// Unknown when the harness has no HomeLogin or no status command, or when
// lookPath does not find its program. Nothing of the output leaves it.
func ProbeHome(ctx context.Context, info Info, lookPath func(string) (string, error), environ func() []string, home string) LoginState {
	if info.HomeLogin == nil || len(info.StatusArgs) == 0 {
		return LoginUnknown
	}
	bin, ok := find(info, lookPath)
	if !ok {
		return LoginUnknown
	}
	env := func() []string {
		base := os.Environ()
		if environ != nil {
			base = environ()
		}
		return HomeLoginEnv(info, home, base)
	}
	st := runProbe(ctx, env, statusTimeout(info), StatusStdoutMax, bin, HomeCommand(info, home, info.StatusArgs)...)
	read := exitStatus
	if info.ReadStatus != nil {
		read = info.ReadStatus
	}
	if got := read(st).Login; got.Known() {
		return got
	}
	return LoginUnknown
}

// withEnv is env with each NAME=value of set in place of any value env
// held for NAME.
func withEnv(env, set []string) []string {
	out := make([]string, 0, len(env)+len(set))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if !slices.ContainsFunc(set, func(s string) bool { return strings.HasPrefix(s, k+"=") }) {
			out = append(out, kv)
		}
	}
	return append(out, set...)
}
