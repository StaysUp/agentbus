package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/cost"
	"github.com/staysup/agentbus/testwait"
)

// The tests build their price files from the built-in table, so a change to
// cost/table.go does not break them.
const model = "claude-opus-5-5"

// priceFile writes a LiteLLM file with one entry: model's built-in standard
// rates, per token, with change applied on top, and returns its path.
func priceFile(t *testing.T, change map[string]float64) string {
	t.Helper()
	p, ok := cost.Default().Lookup(cost.Anthropic, model)
	if !ok {
		t.Fatalf("%s is not in the built-in table", model)
	}
	std := p.Tiers[cost.Standard]
	entry := map[string]any{"litellm_provider": "anthropic"}
	for key, class := range map[string]cost.Class{
		"input_cost_per_token":                      cost.Input,
		"output_cost_per_token":                     cost.Output,
		"cache_read_input_token_cost":               cost.CacheRead,
		"cache_creation_input_token_cost":           cost.CacheWrite5m,
		"cache_creation_input_token_cost_above_1hr": cost.CacheWrite1h,
	} {
		if rate, ok := std[class]; ok {
			entry[key] = rate / 1e6
		}
	}
	for k, v := range change {
		entry[k] = v
	}
	data, err := json.Marshal(map[string]any{model: entry})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "prices.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func builtin(t *testing.T, tier cost.Tier, class cost.Class) float64 {
	t.Helper()
	p, _ := cost.Default().Lookup(cost.Anthropic, model)
	rate, ok := p.Tiers[tier][class]
	if !ok {
		t.Fatalf("%s has no built-in %s %s rate", model, tier, class)
	}
	return rate
}

func check(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestMatchPrintsNothing(t *testing.T) {
	code, out, errOut := check(t, "-file", priceFile(t, nil))
	if code != 0 || out != "" || errOut != "" {
		t.Errorf("code %d, stdout %q, stderr %q; want 0 and no output", code, out, errOut)
	}
}

func TestDriftIsPrinted(t *testing.T) {
	output := builtin(t, cost.Standard, cost.Output)
	batchInput := builtin(t, cost.Batch, cost.Input)
	path := priceFile(t, map[string]float64{
		"output_cost_per_token":        (output + 5) / 1e6,
		"input_cost_per_token_batches": (batchInput + 0.5) / 1e6,
	})
	code, out, _ := check(t, "-file", path)
	if code != 1 {
		t.Errorf("code %d, want 1", code)
	}
	space := regexp.MustCompile(` +`)
	got := strings.Split(space.ReplaceAllString(strings.TrimRight(out, "\n"), " "), "\n")
	want := []string{
		"MODEL RATE BUILT-IN LITELLM",
		"anthropic/" + model + " standard output " + num(output) + " " + num(output+5),
		"anthropic/" + model + " batch input " + num(batchInput) + " " + num(batchInput+0.5),
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("stdout:\n%s\nwant (columns collapsed):\n%s", out, strings.Join(want, "\n"))
	}
}

func TestMissingListsAbsentModels(t *testing.T) {
	code, out, _ := check(t, "-file", priceFile(t, nil), "-missing")
	if code != 0 {
		t.Errorf("code %d, want 0: a missing model is not drift", code)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if n := len(cost.Default().Models()) - 1; len(lines) != n {
		t.Errorf("%d lines, want one per built-in model but %s (%d):\n%s", len(lines), model, n, out)
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "not in the file: ") || strings.HasSuffix(l, "/"+model) {
			t.Errorf("line %q", l)
		}
	}
}

func TestFetch(t *testing.T) {
	body, err := os.ReadFile(priceFile(t, map[string]float64{"output_cost_per_token": 1}))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prices.json" {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	defer srv.Close()

	if code, out, _ := check(t, "-url", srv.URL+"/prices.json"); code != 1 || !strings.Contains(out, "standard output") {
		t.Errorf("fetched file: code %d, stdout %q; want 1 and the drift", code, out)
	}
	if code, _, errOut := check(t, "-url", srv.URL+"/gone.json"); code != 2 || !strings.Contains(errOut, "404") {
		t.Errorf("404: code %d, stderr %q; want 2 and the status", code, errOut)
	}
}

// A per-token price that overflows to +Inf once scaled is drift, not a match.
func TestOverflowingRateIsDrift(t *testing.T) {
	code, out, _ := check(t, "-file", priceFile(t, map[string]float64{"input_cost_per_token": 1e308}))
	if code != 1 || !strings.Contains(out, "standard input") || !strings.Contains(out, "+Inf") {
		t.Errorf("code %d, stdout %q; want 1 and the input rate as +Inf", code, out)
	}
}

// Valid JSON with no LiteLLM entries is refused rather than reported as clean.
func TestFileWithoutPricesIsRefused(t *testing.T) {
	for _, body := range []string{`{}`, `{"error": "moved"}`} {
		path := filepath.Join(t.TempDir(), "prices.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if code, out, errOut := check(t, "-file", path); code != 2 || out != "" || !strings.Contains(errOut, "no model prices") {
			t.Errorf("%s: code %d, stdout %q, stderr %q; want 2 and an error", body, code, out, errOut)
		}
	}
}

func TestFetchTooLarge(t *testing.T) {
	body, err := os.ReadFile(priceFile(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body)
	}))
	defer srv.Close()

	defer func(n int64) { maxPriceFile = n }(maxPriceFile)
	maxPriceFile = int64(len(body)) - 1
	if code, _, errOut := check(t, "-url", srv.URL); code != 2 || !strings.Contains(errOut, "larger than") {
		t.Errorf("code %d, stderr %q; want 2 and a size error", code, errOut)
	}
	maxPriceFile = int64(len(body))
	if code, _, errOut := check(t, "-url", srv.URL); code != 0 {
		t.Errorf("file of exactly the limit: code %d, stderr %q; want 0", code, errOut)
	}
}

func TestUnreadableFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "none.json")
	want := "pricecheck: cannot read " + missing + "\n"
	if code, _, errOut := check(t, "-file", missing); code != 2 || errOut != want {
		t.Errorf("code %d, stderr %q; want 2 and %q", code, errOut, want)
	}
}

// Error text is fixed wording: Go's own messages, and what a server sends,
// are never passed on.
func TestErrorsUseFixedWording(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "prices.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := check(t, "-file", bad); code != 2 || errOut != "pricecheck: "+bad+" is not a JSON price file\n" {
		t.Errorf("bad JSON: code %d, stderr %q; want 2 and fixed wording", code, errOut)
	}

	// A server that answers with a reason phrase of its own.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		bufio.NewReader(c).ReadString('\n')
		io.WriteString(c, "HTTP/1.1 503 Authorization: Bearer secret\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
	}()
	defer ln.Close()
	url := "http://" + ln.Addr().String() + "/prices.json"
	if code, _, errOut := check(t, "-url", url); code != 2 || errOut != "pricecheck: fetch price file: HTTP status 503\n" {
		t.Errorf("503: code %d, stderr %q; want 2 and only the status code", code, errOut)
	}

	// Where nothing answers, Go's dial error stays out.
	if code, _, errOut := check(t, "-url", testwait.NoServer+"/prices.json"); code != 2 || errOut != "pricecheck: fetch price file: the request failed or timed out\n" {
		t.Errorf("refused: code %d, stderr %q; want 2 and fixed wording", code, errOut)
	}
}

// A path given without -file is refused, not ignored in favour of the live file.
func TestPositionalArgumentIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("fetched %s; want no fetch", r.URL)
	}))
	defer srv.Close()

	path := priceFile(t, nil)
	code, out, errOut := check(t, "-url", srv.URL, path)
	if code != 2 || out != "" || !strings.Contains(errOut, "-file") || !strings.Contains(errOut, path) {
		t.Errorf("code %d, stdout %q, stderr %q; want 2, no output and a hint to use -file", code, out, errOut)
	}
}

func TestNum(t *testing.T) {
	// A per-token price scaled back to per million prints as written.
	if got := num(3e-06 * 1e6); got != "3" {
		t.Errorf("num = %q, want 3", got)
	}
	if got := num(0.25); got != strconv.FormatFloat(0.25, 'g', -1, 64) {
		t.Errorf("num(0.25) = %q", got)
	}
}

// A fetched file that fails is named by a fixed label: its temporary path is
// already removed when the error is printed.
func TestFetchedFileErrorsUseALabel(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"{not json", "pricecheck: fetched price file is not a JSON price file\n"},
		{"{}", "pricecheck: fetched price file has no model prices; is it a LiteLLM price file?\n"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, tc.body)
		}))
		code, _, errOut := check(t, "-url", srv.URL)
		srv.Close()
		if code != 2 || errOut != tc.want {
			t.Errorf("%s: code %d, stderr %q; want 2 and %q", tc.body, code, errOut, tc.want)
		}
	}
}

// The fetch follows a redirect only to the same host over https.
func TestFetchRedirects(t *testing.T) {
	body, err := os.ReadFile(priceFile(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("fetched %s on another host; want the redirect refused", r.URL)
	}))
	defer other.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/elsewhere":
			http.Redirect(w, r, other.URL+"/prices.json", http.StatusFound)
		case "/same-host":
			http.Redirect(w, r, "/prices.json", http.StatusFound)
		default:
			w.Write(body)
		}
	}))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "/prices.json", http.StatusMovedPermanently)
			return
		}
		w.Write(body)
	}))
	defer secure.Close()
	defer func(rt http.RoundTripper) { transport = rt }(transport)
	transport = secure.Client().Transport

	if code, _, errOut := check(t, "-url", plain.URL+"/elsewhere"); code != 2 || errOut != "pricecheck: fetch price file: refused a redirect to another host\n" {
		t.Errorf("another host: code %d, stderr %q; want 2 and the refusal", code, errOut)
	}
	if code, _, errOut := check(t, "-url", plain.URL+"/same-host"); code != 2 || errOut != "pricecheck: fetch price file: refused a redirect to http\n" {
		t.Errorf("to http: code %d, stderr %q; want 2 and the refusal", code, errOut)
	}
	if code, _, errOut := check(t, "-url", secure.URL+"/moved"); code != 0 {
		t.Errorf("same host over https: code %d, stderr %q; want 0", code, errOut)
	}
}

// failWriter fails every write, as a closed stdout does.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// A report that cannot be written is an error, not a silent exit 1.
func TestUnwritableReportIsAnError(t *testing.T) {
	var errOut bytes.Buffer
	path := priceFile(t, map[string]float64{"output_cost_per_token": 1})
	if code := run([]string{"-file", path}, failWriter{}, &errOut); code != 2 || errOut.String() != "pricecheck: cannot write the report\n" {
		t.Errorf("code %d, stderr %q; want 2 and the write error", code, errOut.String())
	}
}
