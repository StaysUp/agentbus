package redact

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// A program that fails often prints the command it ran with each argument in
// quotes (#631). A secret has no shape of its own there, such as a database
// password: only the flag before it says what it is. Each want is the text
// up to the value's opening quote, as after a label.
func TestHidesAFlagsValueInAQuotedCommand(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"Python's CalledProcessError",
			`Command '['mysql', '--password', 'FAKEvalue']' returned non-zero exit status 1.`,
			`Command '['mysql', '--password', [hidden]`},
		{"Python, a value with a quote in it",
			`Command '['mysql', '--password', "FAKE'value"]' returned non-zero exit status 1.`,
			`Command '['mysql', '--password', [hidden]`},
		{"Node's spawn error",
			`spawnargs: [ '-y', '@acme/mcp-server', '--api-key', 'FAKEvalue' ]`,
			`spawnargs: [ '-y', '@acme/mcp-server', '--api-key', [hidden]`},
		{"Node, one argument a line",
			"spawnargs: [\n  '--api-key',\n  'FAKEvalue'\n]",
			"spawnargs: [\n  '--api-key',\n  [hidden]"},
		{"JSON", `["psql","--password","FAKEvalue"]`, `["psql","--password",[hidden]`},
		{"JSON in a JSON string",
			`{"error":"[\"psql\",\"--password\",\"FAKEvalue\"]"}`,
			`{"error":"[\"psql\",\"--password\",[hidden]`},
		{"JSON in JSON in JSON",
			`"{\"error\":\"[\\\"psql\\\",\\\"--password\\\",\\\"FAKEvalue\\\"]\"}"`,
			`"{\"error\":\"[\\\"psql\\\",\\\"--password\\\",[hidden]`},
		{"JSON over lines, in a JSON string",
			`{"error":"[\n  \"--password\",\n  \"FAKEvalue\"\n]"}`,
			`{"error":"[\n  \"--password\",\n  [hidden]`},
		{"Go's %q", `exec ["psql" "--password" "FAKEvalue"]: exit status 1`, `exec ["psql" "--password" [hidden]`},
		{"Rust's Command", `"psql" "--password" "FAKEvalue" failed`, `"psql" "--password" [hidden]`},
		{"a shell's quotes", `+ psql '--password' 'FAKEvalue'`, `+ psql '--password' [hidden]`},
		{"one dash, a prefix", `["x","-github-token","FAKEvalue"]`, `["x","-github-token",[hidden]`},
		{"a value of one leading dash", `["x","--token","-FAKEvalue"]`, `["x","--token",[hidden]`},
		{"a flag without a value first",
			`["x","--token","--password","FAKEvalue"]`, `["x","--token","--password",[hidden]`},
		{"a flag of one dash without a value first",
			`["x","-token","-password","FAKEvalue"]`, `["x","-token","-password",[hidden]`},
		{"JSON over lines, in JSON in JSON",
			`"{\"error\":\"[\\n  \\\"--password\\\",\\n  \\\"FAKEvalue\\\"\\n]\"}"`,
			`"{\"error\":\"[\\n  \\\"--password\\\",\\n  [hidden]`},
	} {
		got := ErrorText(c.in)
		if got != c.want {
			t.Errorf("%s:\n in   %q\n got  %q\n want %q", c.name, c.in, got, c.want)
		}
		if again := ErrorText(got); again != got {
			t.Errorf("%s: a second pass changed %q to %q", c.name, got, again)
		}
	}
}

// The same, on what the encoders really write rather than on copies of it.
func TestHidesAFlagsValueAsGoWritesIt(t *testing.T) {
	argv := []string{"psql", "--password", `FAKE "va\lue`, "-h", "db"}
	j, err := json.Marshal(argv)
	if err != nil {
		t.Fatal(err)
	}
	nested, err := json.Marshal(map[string]string{"error": string(j)})
	if err != nil {
		t.Fatal(err)
	}
	lines, err := json.MarshalIndent(argv, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	deep := string(lines)
	for range 3 {
		b, err := json.Marshal(map[string]string{"error": deep})
		if err != nil {
			t.Fatal(err)
		}
		deep = string(b)
	}
	for _, s := range []string{string(j), string(nested), string(lines), deep, fmt.Sprintf("%q", argv), fmt.Sprintf("%#v", argv)} {
		if got := ErrorText(s); strings.Contains(got, "FAKE") || strings.Contains(got, "lue") || !strings.Contains(got, "--password") {
			t.Errorf("ErrorText(%q) = %q", s, got)
		}
	}
}

// A quoted flag that no quoted value follows is a message about the flag, and
// the message is what the person needs to read.
func TestAMessageAboutAQuotedFlagStays(t *testing.T) {
	for _, s := range []string{
		`error: option '--token' is required`,
		`unknown flag "--password", see --help`,
		`error: one of '--token', '--password' is required`,
		`error: one of "--token" "--password" is required`,
		`error: one of '--token', '-password' is required`,
		`error: one of "-token" "-password" is required`,
		`["x","--token","--verbose"]`,
		`["x","--token"]`,
		`["x","--max-tokens","4096"]`,
		`["x","--password-file","/run/secrets/db"]`,
		`["x","--foreign-key","users"]`,
		`["x","my--token","4096"]`,
	} {
		if got := ErrorText(s); got != s {
			t.Errorf("changed:\n in  %q\n got %q", s, got)
		}
	}
}

// String also decides whether a package or an integration's answer is taken,
// so a quoted command there is left as it was before ErrorText.
func TestStringLeavesAQuotedCommand(t *testing.T) {
	for _, s := range []string{
		`"args": ["--api-key", "YOUR_KEY"]`,
		`args: ["--token", "$inputs.token"]`,
	} {
		if got := String(s); got != s {
			t.Errorf("changed:\n in  %q\n got %q", s, got)
		}
	}
}

// Every way printers quote one argument, for the flag and its value alike,
// and a value that starts with two dashes but looks like no option (review
// of #631's fix). Made up.
func TestHidesAFlagsValueAsEachPrinterQuotesIt(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"Node's backticks, a value with both quotes",
			"spawnargs: [ '--api-key', `FAKE'va\"lue` ]", "spawnargs: [ '--api-key', [hidden]"},
		{"Python's bytes", `[b'printf', b'--password', b'FAKEvalue']`, `[b'printf', b'--password', [hidden]`},
		{"Python's bytes, double quotes", `[b"--password", b"FAKE'value"]`, `[b"--password", [hidden]`},
		{"bash's set -x", `+ mysql '--password' $'FAKE\nvalue'`, `+ mysql '--password' [hidden]`},
		{"Ruby's inspect", `["mysql", "--password", "FAKEvalue"]`, `["mysql", "--password", [hidden]`},
		{"PowerShell", `& mysql '--password' 'FAKE''value'`, `& mysql '--password' [hidden]`},
		{"Rust's pretty Debug", "args: [\n        \"--password\",\n        \"FAKEvalue\",\n    ]",
			"args: [\n        \"--password\",\n        [hidden]"},
		{"Go's %#q", "[`psql` `--password` `FAKEvalue`]", "[`psql` `--password` [hidden]"},
		{"a value of two dashes and capitals", `["--password","--FAKEvalue"]`, `["--password",[hidden]`},
		{"a value of two dashes and digits", `["--password","--hunter2"]`, `["--password",[hidden]`},
		{"a value of two dashes alone", `["--password","--"]`, `["--password",[hidden]`},
		{"a value of two dashes and a space", `["--password","--fake value"]`, `["--password",[hidden]`},
		{"an option, then the value", `["--token","--verbose","--password","FAKEvalue"]`,
			`["--token","--verbose","--password",[hidden]`},
		{"an option with =, then the value", `["--token","--log-level=debug","--password","FAKEvalue"]`,
			`["--token","--log-level=debug","--password",[hidden]`},
	} {
		if got := ErrorText(c.in); got != c.want {
			t.Errorf("%s:\n in   %q\n got  %q\n want %q", c.name, c.in, got, c.want)
		}
	}
	for _, s := range []string{
		`error: one of '--token', '--password' is required`,
		"error: one of `--token`, `--password` is required",
		`["x","--token","--log-level=debug"]`,
		`[b'x', b'--token', b'--no-cache']`,
		`["x","--token","--dry_run"]`,
	} {
		if got := ErrorText(s); got != s {
			t.Errorf("changed:\n in  %q\n got %q", s, got)
		}
	}
}

// Python 2's repr writes text as u'...'. Made up.
func TestHidesAFlagsValueInPython2Text(t *testing.T) {
	in := `[u'mysql', u'--password', u'FAKEvalue']`
	if got, want := ErrorText(in), `[u'mysql', u'--password', [hidden]`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
