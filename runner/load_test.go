package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
)

// linuxHost is what a Linux machine of 4 GB with two CPUs says of itself:
// 0.9 GB free, 3.4 GB available.
var linuxHost = map[string]string{
	"/proc/meminfo": "MemTotal:        4013220 kB\nMemFree:          912000 kB\nMemAvailable:    3401888 kB\nBuffers:          102400 kB\n",
	"/proc/stat": "cpu  1000 50 300 8000 200 10 40 100 70 5\ncpu0 500 25 150 4000 100 5 20 50 35 2\ncpu1 500 25 150 4000 100 5 20 50 35 3\n" +
		"intr 12345\nctxt 99\n",
	"/proc/pressure/memory": "some avg10=0.00 avg60=0.00 avg300=0.00 total=1000000\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=400000\n",
	"/proc/pressure/cpu":    "some avg10=1.20 avg60=0.80 avg300=0.10 total=5000000\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n",
	"/proc/self/cgroup":     "0::/system.slice/agentbus.service\n",
}

// with is m with the files of more in place of its own; "" takes one away.
func with(m map[string]string, more map[string]string) map[string]string {
	out := map[string]string{}
	for _, from := range []map[string]string{m, more} {
		for k, v := range from {
			out[k] = v
			if v == "" {
				delete(out, k)
			}
		}
	}
	return out
}

func linuxAt(at time.Time, files map[string]string) machineReading {
	return readLinux(at, func(name string) (string, bool) { s, ok := files[name]; return s, ok })
}

func ptr[T any](v T) *T { return &v }

// wantLoad fails unless got is want, as the report sends them.
func wantLoad(t *testing.T, got, want *queue.LoadReport) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(want)
		t.Errorf("load %s\nwant %s", g, w)
	}
}

var loadStart = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

// A Linux machine: available is the kernel's estimate and not the free
// memory, and each share is over the time between the two readings.
func TestLoadOfALinuxMachine(t *testing.T) {
	was := linuxAt(loadStart, linuxHost)
	// Ten seconds later: 300 ticks busy (20 of them taken by the host), 900
	// idle and 800 waiting for a disk; 1 s with a wait for memory, 5 s for a
	// CPU.
	now := linuxAt(loadStart.Add(10*time.Second), with(linuxHost, map[string]string{
		"/proc/stat":            "cpu  1200 50 380 8900 1000 10 40 120 90 5\n",
		"/proc/pressure/memory": "some avg10=9.00 avg60=1.00 avg300=0.10 total=2000000\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=900000\n",
		"/proc/pressure/cpu":    "some avg10=40.00 avg60=9.00 avg300=1.00 total=10000000\n",
	}))
	wantLoad(t, loadBetween(was, now), &queue.LoadReport{Scope: "host", MemoryLimit: ptr(int64(4013220 * 1024)), MemoryAvailable: ptr(int64(3401888 * 1024)),
		CPUUtilization: ptr(0.15), MemoryStalled: ptr(0.1), CPUStalled: ptr(0.5)})

	// Nothing waited and no CPU worked: 0, which is a reading.
	idle := linuxAt(loadStart.Add(10*time.Second), with(linuxHost, map[string]string{"/proc/stat": "cpu  1000 50 300 9000 200 10 40 100 70 5\n"}))
	if l := loadBetween(was, idle); l.CPUUtilization == nil || *l.CPUUtilization != 0 || l.MemoryStalled == nil || *l.MemoryStalled != 0 || l.CPUStalled == nil || *l.CPUStalled != 0 {
		t.Errorf("an idle machine: %+v, want three readings of 0", l)
	}
	// The counter and the clock are read a moment apart: never more than 1.
	full := linuxAt(loadStart.Add(time.Second), with(linuxHost, map[string]string{"/proc/pressure/cpu": "some avg10=0.00 avg60=0.00 avg300=0.00 total=6000100\n"}))
	if l := loadBetween(was, full); l.CPUStalled == nil || *l.CPUStalled != 1 {
		t.Errorf("a machine that waited all the time: %+v, want cpu_stalled 1", l)
	}
}

// What cannot be read is left out, and the rest stays.
func TestLoadLeavesOutWhatItCannotRead(t *testing.T) {
	host := ptr(int64(4013220 * 1024))
	later := loadStart.Add(time.Second)
	// A kernel without pressure files, or older than MemAvailable.
	bare := with(linuxHost, map[string]string{"/proc/pressure/memory": "", "/proc/pressure/cpu": "", "/proc/stat": "",
		"/proc/meminfo": "MemTotal:        4013220 kB\nMemFree:          912000 kB\n"})
	wantLoad(t, loadBetween(linuxAt(loadStart, bare), linuxAt(later, bare)), &queue.LoadReport{Scope: "host", MemoryLimit: host})
	// The first reading has none before it: no share.
	wantLoad(t, loadBetween(machineReading{}, linuxAt(loadStart, linuxHost)), &queue.LoadReport{Scope: "host", MemoryLimit: host, MemoryAvailable: ptr(int64(3401888 * 1024))})
	// Counters that went back.
	back := with(linuxHost, map[string]string{"/proc/stat": "cpu  10 5 3 9000 2 1 4 1 7 5\n", "/proc/pressure/memory": "some avg10=0.00 avg60=0.00 avg300=0.00 total=1\n"})
	if l := loadBetween(linuxAt(loadStart, linuxHost), linuxAt(later, back)); l.CPUUtilization != nil || l.MemoryStalled != nil || l.CPUStalled == nil {
		t.Errorf("counters that went back: %+v, want no share of them", l)
	}
	// Nothing at all: no load, not an empty one.
	if l := loadBetween(linuxAt(loadStart, nil), linuxAt(later, nil)); l != nil {
		t.Errorf("a machine nothing can be read of: %+v, want no load", l)
	}
	for _, s := range []string{"", "cpu", "cpu  1 2 3", "cpu  1 2 x 4 5 6 7 8", "cpu0 1 2 3 4 5 6 7 8"} {
		if c := statTicks(s); c != nil {
			t.Errorf("statTicks(%q) = %+v, want nil", s, *c)
		}
	}
}

// A counter of 32 bits that filled up and began again is read across it.
func TestLoadReadsACPUCounterThatBeganAgain(t *testing.T) {
	was := machineReading{at: loadStart, cpu: &cpuTicks{busy: 1<<32 - 100, idle: 1<<32 - 200}}
	now := machineReading{at: loadStart.Add(time.Second), cpu: &cpuTicks{busy: 200, idle: 700}}
	if l := loadBetween(was, now); l == nil || l.CPUUtilization == nil || *l.CPUUtilization != 0.25 {
		t.Errorf("load %+v, want cpu_utilization 300 of 1200", l)
	}
}

// Under a cgroup v2 memory limit, on a machine with more left than that,
// memory is the limit less the working set, and the stalls are the cgroup's own.
func TestLoadInACgroup(t *testing.T) {
	const gb = int64(1 << 30)
	container := with(linuxHost, map[string]string{
		"/proc/self/cgroup":              "0::/\n",
		"/sys/fs/cgroup/memory.max":      "2147483648\n",
		"/sys/fs/cgroup/memory.current":  "1610612736\n",
		"/sys/fs/cgroup/memory.stat":     "anon 1000\nfile 805306368\nactive_file 268435456\ninactive_file 536870912\n",
		"/sys/fs/cgroup/memory.pressure": "some avg10=0.00 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n",
		"/sys/fs/cgroup/cpu.pressure":    "some avg10=0.00 avg60=0.00 avg300=0.00 total=100\n",
	})
	// The machine itself waited all along; the cgroup for a quarter and a half.
	later := with(container, map[string]string{
		"/proc/stat":                     "cpu  1200 50 400 8600 200 10 40 100 90 5\n",
		"/proc/pressure/memory":          "some avg10=99.00 avg60=99.00 avg300=99.00 total=9000000\n",
		"/sys/fs/cgroup/memory.pressure": "some avg10=0.00 avg60=0.00 avg300=0.00 total=500000\n",
		"/sys/fs/cgroup/cpu.pressure":    "some avg10=0.00 avg60=0.00 avg300=0.00 total=1000100\n",
	})
	end := loadStart.Add(2 * time.Second)
	wantLoad(t, loadBetween(linuxAt(loadStart, container), linuxAt(end, later)), &queue.LoadReport{Scope: "cgroup", MemoryLimit: ptr(2 * gb), MemoryAvailable: ptr(gb),
		CPUUtilization: ptr(300.0 / 900), MemoryStalled: ptr(0.25), CPUStalled: ptr(0.5)})

	// More in use than the limit, for a moment: nothing is available.
	if m := linuxAt(loadStart, with(container, map[string]string{"/sys/fs/cgroup/memory.current": "3221225472\n"})); m.available == nil || *m.available != 0 {
		t.Errorf("over its limit: available %v, want 0", m.available)
	}
	// What the cgroup does not say is left out, never the machine's number.
	silent := with(container, map[string]string{"/sys/fs/cgroup/memory.stat": "", "/sys/fs/cgroup/memory.pressure": "", "/sys/fs/cgroup/cpu.pressure": ""})
	if l := loadBetween(linuxAt(loadStart, silent), linuxAt(end, silent)); l.Scope != "cgroup" || *l.MemoryLimit != 2*gb || l.MemoryAvailable != nil || l.MemoryStalled != nil || l.CPUStalled != nil {
		t.Errorf("a cgroup with no stat and no pressure files: %+v", l)
	}
	// A limit put on between two readings: the stalls of two groups are no share.
	booted := with(linuxHost, map[string]string{"/proc/pressure/memory": "some avg10=0.00 avg60=0.00 avg300=0.00 total=1\n", "/proc/pressure/cpu": "some avg10=0.00 avg60=0.00 avg300=0.00 total=1\n"})
	if l := loadBetween(linuxAt(loadStart, booted), linuxAt(end, later)); l.Scope != "cgroup" || l.MemoryStalled != nil || l.CPUStalled != nil {
		t.Errorf("across a change of group: %+v, want no stalls", l)
	}
}

// Which limit counts: the smallest one over the runner, and none when there
// is none, when it is no less than the machine, or on cgroup v1. The memory in
// use and the stalls are then of that same cgroup, or of the machine.
func TestLoadScope(t *testing.T) {
	const unit, slice = "/sys/fs/cgroup/system.slice/agentbus.service", "/sys/fs/cgroup/system.slice"
	const mb, host = int64(1 << 20), int64(4013220 * 1024)
	// What each cgroup says of itself: no number of one is the other's.
	both := with(linuxHost, map[string]string{
		unit + "/memory.current":   "104857600\n",
		unit + "/memory.stat":      "inactive_file 0\n",
		unit + "/memory.pressure":  "some avg10=0.00 avg60=0.00 avg300=0.00 total=11\n",
		unit + "/cpu.pressure":     "some avg10=0.00 avg60=0.00 avg300=0.00 total=12\n",
		slice + "/memory.current":  "314572800\n",
		slice + "/memory.stat":     "inactive_file 104857600\n",
		slice + "/memory.pressure": "some avg10=0.00 avg60=0.00 avg300=0.00 total=21\n",
		slice + "/cpu.pressure":    "some avg10=0.00 avg60=0.00 avg300=0.00 total=22\n",
	})
	type want struct {
		scope                  string
		limit, available       int64
		memStalled, cpuStalled int64
	}
	ofUnit := want{"cgroup", 1024 * mb, 924 * mb, 11, 12}
	ofSlice := want{"cgroup", 1024 * mb, 824 * mb, 21, 22}
	ofHost := want{"host", host, 3401888 * 1024, 1000000, 5000000}
	for _, c := range []struct {
		name  string
		files map[string]string
		want  want
	}{
		{"its own", map[string]string{unit + "/memory.max": "1073741824\n", slice + "/memory.max": "max\n"}, ofUnit},
		{"one above it", map[string]string{unit + "/memory.max": "max\n", slice + "/memory.max": "1073741824\n"}, ofSlice},
		{"both, its own smaller", map[string]string{unit + "/memory.max": "1073741824\n", slice + "/memory.max": "2147483648\n"}, ofUnit},
		{"both, the one above smaller", map[string]string{unit + "/memory.max": "2147483648\n", slice + "/memory.max": "1073741824\n"}, ofSlice},
		{"none", map[string]string{unit + "/memory.max": "max\n", slice + "/memory.max": "max\n"}, ofHost},
		{"no less than the machine", map[string]string{unit + "/memory.max": "68719476736\n"}, ofHost},
		{"cgroup v1", map[string]string{"/proc/self/cgroup": "5:memory:/docker/abc\n1:name=systemd:/docker/abc\n",
			"/sys/fs/cgroup/memory/memory.limit_in_bytes": "1073741824\n"}, ofHost},
		{"a cgroup out of its view", map[string]string{"/proc/self/cgroup": "0::/../other\n", "/sys/fs/cgroup/other/memory.max": "1073741824\n"}, ofHost},
	} {
		m := linuxAt(loadStart, with(both, c.files))
		if m.limit == nil || m.available == nil || m.memStalled == nil || m.cpuStalled == nil {
			t.Errorf("%s: %+v, want every number", c.name, m)
			continue
		}
		if got := (want{m.scope, *m.limit, *m.available, *m.memStalled, *m.cpuStalled}); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// A cgroup with room under its limit, on a machine with less left than that:
// what is available is what the machine has. A machine that does not say
// leaves the cgroup's own number.
func TestLoadInACgroupOnAShortMachine(t *testing.T) {
	const gb = int64(1 << 30)
	files := with(linuxHost, map[string]string{
		"/proc/meminfo":                 "MemTotal:       16777216 kB\nMemFree:          102400 kB\nMemAvailable:     512000 kB\n",
		"/proc/self/cgroup":             "0::/\n",
		"/sys/fs/cgroup/memory.max":     "8589934592\n",
		"/sys/fs/cgroup/memory.current": "1073741824\n",
		"/sys/fs/cgroup/memory.stat":    "inactive_file 0\n",
	})
	silent := with(files, map[string]string{"/proc/meminfo": "MemTotal:       16777216 kB\n"})
	for _, c := range []struct {
		name  string
		files map[string]string
		want  int64
	}{{"500 MiB left on the machine", files, 512000 * 1024}, {"a machine that does not say", silent, 7 * gb}} {
		m := linuxAt(loadStart, c.files)
		if m.scope != "cgroup" || m.limit == nil || *m.limit != 8*gb || m.available == nil || *m.available != c.want {
			g, _ := json.Marshal(loadBetween(m, m))
			t.Errorf("%s: %s, want %d available of %d", c.name, g, c.want, 8*gb)
		}
	}
}

// A cgroup with room under its own limit, in one that has less left under a
// larger limit: the kernel holds the runner to both, so what is available is
// the smaller. The limit and the stalls stay those of the smallest limit.
func TestLoadInACgroupUnderAFullerOne(t *testing.T) {
	const unit, slice = "/sys/fs/cgroup/system.slice/agentbus.service", "/sys/fs/cgroup/system.slice"
	const mb = int64(1 << 20)
	// The unit uses 100 MiB of its 1 GiB. The slice has 1.9 GiB in use of its
	// 2 GiB, 50 MiB of it file cache the kernel gives back first.
	files := with(linuxHost, map[string]string{
		unit + "/memory.max":       "1073741824\n",
		unit + "/memory.current":   "104857600\n",
		unit + "/memory.stat":      "inactive_file 0\n",
		unit + "/memory.pressure":  "some avg10=0.00 avg60=0.00 avg300=0.00 total=11\n",
		slice + "/memory.max":      "2147483648\n",
		slice + "/memory.current":  "2042626048\n",
		slice + "/memory.stat":     "inactive_file 52428800\n",
		slice + "/memory.pressure": "some avg10=0.00 avg60=0.00 avg300=0.00 total=21\n",
	})
	for _, c := range []struct {
		name  string
		files map[string]string
		want  int64
	}{
		{"100 MiB and its cache left in the slice", files, 150 * mb},
		{"the slice over its limit", with(files, map[string]string{slice + "/memory.current": "3221225472\n"}), 0},
		{"two limits of one size", with(files, map[string]string{unit + "/memory.max": "2147483648\n"}), 150 * mb},
		{"a slice that does not say", with(files, map[string]string{slice + "/memory.stat": ""}), 924 * mb},
		{"a machine with less left than both", with(files, map[string]string{"/proc/meminfo": "MemTotal: 4013220 kB\nMemAvailable: 51200 kB\n"}), 50 * mb},
	} {
		m := linuxAt(loadStart, c.files)
		if m.scope != "cgroup" || m.group != unit || m.memStalled == nil || *m.memStalled != 11 {
			t.Errorf("%s: %+v, want the unit's own limit and stalls", c.name, m)
		}
		if m.available == nil || *m.available != c.want {
			g, _ := json.Marshal(loadBetween(m, m))
			t.Errorf("%s: %s, want %d available", c.name, g, c.want)
		}
	}
}

// Two readings with no time between them, or a clock that went back, say
// nothing of stalls, and no CPU ticks between them nothing of the CPU. What
// does not rest on them stays.
func TestLoadWithNothingBetweenTwoReadings(t *testing.T) {
	was := linuxAt(loadStart, linuxHost)
	moved := with(linuxHost, map[string]string{
		"/proc/stat":            "cpu  1300 50 300 8900 200 10 40 100 70 5\n",
		"/proc/pressure/memory": "some avg10=0.00 avg60=0.00 avg300=0.00 total=1000500\n",
		"/proc/pressure/cpu":    "some avg10=0.00 avg60=0.00 avg300=0.00 total=5000500\n",
	})
	for _, over := range []time.Duration{0, -time.Second} {
		l := loadBetween(was, linuxAt(loadStart.Add(over), moved))
		if l.MemoryStalled != nil || l.CPUStalled != nil || l.CPUUtilization == nil || *l.CPUUtilization != 0.25 {
			t.Errorf("%v between two readings: %+v, want no stalls and cpu_utilization 0.25", over, l)
		}
	}
	l := loadBetween(was, linuxAt(loadStart.Add(time.Second), linuxHost))
	if l.CPUUtilization != nil || l.MemoryStalled == nil || *l.MemoryStalled != 0 || l.MemoryAvailable == nil {
		t.Errorf("no CPU ticks between two readings: %+v, want no cpu_utilization and the rest", l)
	}
}

// This machine's own reading: the system's calls and files are read as they
// are shaped here.
func TestLoadOfThisMachine(t *testing.T) {
	m := readMachine()
	if m.limit == nil || m.available == nil || m.cpu == nil {
		t.Fatalf("limit %v, available %v, cpu %v: want all three", m.limit, m.available, m.cpu)
	}
	if *m.limit < 1<<28 || *m.available <= 0 || *m.available > *m.limit {
		t.Errorf("available %d of %d bytes", *m.available, *m.limit)
	}
	if m.cpu.busy == 0 && m.cpu.idle == 0 {
		t.Error("its CPUs were never busy and never idle")
	}
}

// The runner sends its load only to a control that reads it, and measures it
// once a probe: a beat between two probes sends the same one.
func TestLoadIsSentToAControlThatReadsIt(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var b struct{ Capabilities json.RawMessage }
		_ = json.NewDecoder(req.Body).Decode(&b)
		sent = append(sent, string(b.Capabilities))
		_ = json.NewEncoder(w).Encode(jobs.RunnerBeatReply{Protocol: jobs.ProtocolVersion})
	}))
	t.Cleanup(srv.Close)
	r, _ := storageRunner(t)
	r.cfg.HTTP, r.cfg.Queue = srv.Client(), srv.URL
	r.measureLoad()
	for _, c := range []struct {
		control int32
		want    bool
	}{{0, false}, {28, false}, {29, true}} {
		r.ctlProto.Store(c.control)
		if b, _ := json.Marshal(r.caps([]harness.Report{})); strings.Contains(string(b), `"load":{"scope":`) != c.want {
			t.Errorf("to a control of protocol %d: %s, want load %v", c.control, b, c.want)
		}
	}
	r.probes = 1
	r.beat(context.Background())
	r.beat(context.Background())
	if len(sent) != 1 || !strings.Contains(sent[0], `"load":`) {
		t.Errorf("two beats of one probe sent %q, want one report with its load", sent)
	}
}
