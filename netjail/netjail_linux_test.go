package netjail

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/staysup/agentbus/racetest"
)

// With testAgent set, the test binary is the agent: it tries every way out
// and prints what happened, one line each.
const testAgent = "NETJAIL_TEST_AGENT"

func TestMain(m *testing.M) {
	if v := os.Getenv(testAgent); v != "" {
		agent(v)
		os.Exit(0)
	}
	// The agent child skips the race exit pause (racetest).
	racetest.Setenv()
	os.Exit(m.Run())
}

// agent is the closed-off agent. v is "<forwarded addr> <site port>".
func agent(v string) {
	fwd, sitePort, _ := strings.Cut(v, " ")
	out := func(name string, err error) {
		if err != nil {
			fmt.Printf("%s: no\n", name)
			return
		}
		fmt.Printf("%s: yes\n", name)
	}
	get := func(c *http.Client, u string) error {
		resp, err := c.Get(u)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("%d", resp.StatusCode)
		}
		return nil
	}
	// A way out that must be open has no time limit: a slow machine only
	// makes it slow. One that must be closed has one, as a closed way may
	// drop packets rather than refuse them: running out of time is a no,
	// the answer wanted, and slowness cannot make it a yes.
	open := &http.Client{Transport: &http.Transport{Proxy: nil}}
	direct := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 5 * time.Second}
	proxied := &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}, Timeout: 5 * time.Second}
	// localhost is left out of the proxy by NO_PROXY; name it by its
	// proxy URL so the request goes through the proxy.
	pu, _ := url.Parse(os.Getenv("HTTP_PROXY"))
	forced := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}

	out("forwarded", get(open, "http://"+fwd+"/"))
	out("allowed-via-proxy", get(forced, "http://localhost:"+sitePort+"/"))
	out("site-direct", get(direct, "http://127.0.0.1:"+sitePort+"/"))
	out("not-listed", get(proxied, "http://blocked.example/"))
	_, err := net.DialTimeout("tcp", "1.1.1.1:443", 3*time.Second)
	out("raw-ip", err)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, err = net.DefaultResolver.LookupHost(ctx, "example.com")
	cancel()
	out("dns", err)
	out("rejoin", rejoin())
	mnt, _ := os.Readlink("/proc/self/ns/mnt")
	fmt.Printf("mnt: %s\n", mnt)
	fmt.Printf("uid: %d\n", os.Getuid())
	fmt.Printf("ambient: %s\n", capAmb())
	fmt.Printf("bnd: %s\n", capBnd())
}

// needJail skips a test on a machine that cannot close an agent off, with
// the reason, or fails it when AGENTBUS_TEST_WALL is "required": the CI job
// that installs the AppArmor profile on Ubuntu 24.04 sets it, so a skip
// there cannot pass for a result.
func needJail(t *testing.T) {
	t.Helper()
	if err := Check(); err != nil {
		if os.Getenv("AGENTBUS_TEST_WALL") == "required" {
			t.Fatalf("this machine cannot close an agent off: %v", err)
		}
		t.Skipf("this machine cannot close an agent off: %v", err)
	}
}

// A real agent closed off: it reaches the forwarded address and an
// allowed host through the proxy, and nothing else; the proxy reports the
// refusal. As a normal user and as root.
func TestAgentClosedOff(t *testing.T) {
	needJail(t)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	gw := httptest.NewServer(ok) // forwarded, as a gateway is
	defer gw.Close()
	site := httptest.NewServer(ok) // reached through the proxy only
	defer site.Close()
	gwAddr := strings.TrimPrefix(gw.URL, "http://")
	_, sitePort, _ := net.SplitHostPort(strings.TrimPrefix(site.URL, "http://"))
	var got refusals
	j := New(Spec{Forward: []string{gwAddr}, Allow: []string{"localhost"}, Refused: got.add})
	defer j.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(append(os.Environ(), j.Env()...), testAgent+"="+gwAddr+" "+sitePort)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := j.Start(cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("agent: %v\n%s", err, stderr.String())
	}
	want := map[string]string{"forwarded": "yes", "allowed-via-proxy": "yes", "site-direct": "no",
		"not-listed": "no", "raw-ip": "no", "dns": "no", "uid": fmt.Sprint(os.Getuid()), "ambient": "0000000000000000", "rejoin": "no"}
	sc := bufio.NewScanner(&stdout)
	seen, mnt, bnd := 0, "", ""
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), ": ")
		if k == "mnt" {
			mnt = v
			continue
		}
		if k == "bnd" {
			bnd = v
			continue
		}
		if w, ok := want[k]; ok {
			seen++
			if v != w {
				t.Errorf("%s: %s, want %s", k, v, w)
			}
		}
	}
	if seen != len(want) {
		t.Errorf("agent said:\n%s\n%s", stdout.String(), stderr.String())
	}
	// The agent's mount namespace is its own: that is where the host's
	// resolver sockets are hidden (an agent kept the runner's when the
	// network namespace alone was made, and resolved names through them).
	own, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil {
		t.Fatal(err)
	}
	if mnt == "" {
		t.Error("the agent did not say its mount namespace")
	} else if mnt == own {
		t.Errorf("the agent kept the runner's mount namespace (%s)", mnt)
	}
	// CAP_SYS_ADMIN (bit 21) is out of the agent's bounding set: a root agent
	// cannot regain it on execve and undo the read-only resolver masks.
	const capSysAdmin = 21
	if bnd == "" {
		t.Error("the agent did not say its capability bounding set")
	} else if n, err := strconv.ParseUint(bnd, 16, 64); err != nil {
		t.Errorf("the agent's capability bounding set %q: %v", bnd, err)
	} else if n&(1<<capSysAdmin) != 0 {
		t.Errorf("the agent's bounding set still holds CAP_SYS_ADMIN (%s)", bnd)
	}
	r := got.all()
	if len(r) != 1 || r[0] != "blocked.example:80 blocked.example is not in Allow hosts in Settings (Isolation, Network)" {
		t.Errorf("refusals: %q", r)
	}
}

// A helper that cannot ready the namespace refuses with why, and nothing
// runs.
func TestStartRefusesWithWhy(t *testing.T) {
	needJail(t)
	// An address no namespace has: the helper cannot listen there.
	j := New(Spec{Forward: []string{"192.0.2.1:9"}})
	defer j.Close()
	cmd := exec.Command("/bin/true")
	err := j.Start(cmd)
	if err == nil || !strings.Contains(err.Error(), "192.0.2.1:9 could not be listened on in the agent's namespace") {
		t.Fatalf("err = %v", err)
	}
	if cmd.ProcessState == nil {
		t.Error("the helper was not waited for")
	}
}

// capBnd is this process's capability bounding set, as /proc says it.
func capBnd() string {
	b, _ := os.ReadFile("/proc/self/status")
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "CapBnd:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return "unknown"
}

// capAmb is this process's ambient capabilities, as /proc says them.
func capAmb() string {
	b, _ := os.ReadFile("/proc/self/status")
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "CapAmb:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return "unknown"
}

// rejoin tries to join the network of process 1, outside: as setns(2)
// does for nsenter -t 1 -n.
func rejoin() error {
	f, err := os.Open("/proc/1/ns/net")
	if err != nil {
		return err
	}
	defer f.Close()
	runtime.LockOSThread() // the thread ends with the agent
	return unix.Setns(int(f.Fd()), unix.CLONE_NEWNET)
}

// A helper refused permission marks its reason, and the runner adds the
// AppArmor advice itself, outside the namespace: CI on Ubuntu 24.04 showed
// the helper, inside it, reading a root-owned test binary as open to
// others. Other reasons pass as they are.
func TestReceiveAddsAdviceOutside(t *testing.T) {
	for _, c := range []struct{ sent, want string }{
		{"refused: " + refusedPerm + "loopback could not be brought up", "loopback could not be brought up" + AppArmorAdvice()},
		{"refused: 192.0.2.1:9 could not be listened on", "192.0.2.1:9 could not be listened on"},
	} {
		pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := unix.Sendmsg(pair[1], []byte(c.sent), nil, nil, 0); err != nil {
			t.Fatal(err)
		}
		_, why := receive(pair[0], 0)
		unix.Close(pair[0])
		unix.Close(pair[1])
		if why != c.want || strings.Contains(why, refusedPerm) {
			t.Errorf("%q: got %q, want %q", c.sent, why, c.want)
		}
	}
}
