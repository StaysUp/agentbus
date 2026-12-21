package credentials

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// marked is the made-up value these tests keep and look for. Not a key.
const marked = "sk-ant-api03-FAKEsecretstoreMARK0123456789abcdef"

func value(t *testing.T, s string) Value {
	t.Helper()
	v, err := NewValue([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func name(t *testing.T, s string) Name {
	t.Helper()
	n, err := ParseName(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// files is a Files in a temporary folder, with its record.
func files(t *testing.T) (*Files, *[]Change) {
	t.Helper()
	var rec []Change
	f := &Files{Dir: filepath.Join(t.TempDir(), "secrets"), Record: func(c Change) error {
		rec = append(rec, c)
		return nil
	}, Now: func() time.Time { return time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC) }}
	return f, &rec
}

var anyVersion = Write{Expect: Expect{Any: true}}

// A Value shows [secret] wherever it is printed, encoded or logged, alone
// or inside another value.
func TestValueNeverShows(t *testing.T) {
	v := value(t, marked)
	type holder struct {
		V Value
		P *Value
	}
	h := holder{V: v, P: &v}
	var outs []string
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%T %v"} {
		outs = append(outs, fmt.Sprintf(verb, v), fmt.Sprintf(verb, h), fmt.Sprintf(verb, &v))
	}
	outs = append(outs, fmt.Sprint(v), fmt.Sprintln(v, h), v.String())
	for _, x := range []any{v, h, &v, []Value{v}, map[string]Value{"k": v}} {
		b, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		outs = append(outs, string(b))
	}
	var buf bytes.Buffer
	for _, lg := range []*slog.Logger{slog.New(slog.NewJSONHandler(&buf, nil)), slog.New(slog.NewTextHandler(&buf, nil))} {
		lg.Info("set", "value", v, "holder", h)
		lg.Info("set", slog.Any("v", v))
	}
	outs = append(outs, buf.String())
	for _, o := range outs {
		if strings.Contains(o, marked) || strings.Contains(o, fmt.Sprintf("%x", marked)) {
			t.Fatalf("the value shows: %s", o)
		}
	}
	if got := fmt.Sprintf("%v", v); got != Hidden {
		t.Fatalf("%%v = %q, want %q", got, Hidden)
	}
	if b, _ := json.Marshal(v); string(b) != `"[secret]"` {
		t.Fatalf("json = %s", b)
	}
	if !strings.Contains(buf.String(), Hidden) {
		t.Fatalf("slog wrote no %s: %s", Hidden, buf.String())
	}
}

func TestNamesAndValues(t *testing.T) {
	for _, s := range []string{"model/anthropic", "login/codex", "integration/github", "a/b", "x_1/y-2"} {
		if n, err := ParseName(s); err != nil || n.String() != s {
			t.Errorf("%q: %v %q", s, err, n)
		}
	}
	for _, s := range []string{"", "model", "model/", "/x", "model/anthropic/x", "Model/x", "model/a.b", "../x", "model/..",
		"model/ x", "-a/b", strings.Repeat("a", 65) + "/b"} {
		if _, err := ParseName(s); !errors.Is(err, ErrBadName) {
			t.Errorf("%q: %v, want ErrBadName", s, err)
		}
	}
	// A value the redactor would not remember is refused (review
	// t_4d53537a56f00bca): short, plain words, or only digits.
	for _, s := range []string{"", "  ", "a b", "a\nb", strings.Repeat("k", MaxKeyLen+1), "FAKE1234", "abcdefghijklmnopqrstuvwxyz",
		"model/anthropic.key-name", "12345678901234567890"} {
		_, err := NewValue([]byte(s))
		if !errors.Is(err, ErrBadValue) {
			t.Errorf("%q: %v, want ErrBadValue", s, err)
		}
		if err != nil && strings.Contains(err.Error(), "k") && strings.Contains(err.Error(), strings.Repeat("k", 10)) {
			t.Errorf("the error quotes the value: %v", err)
		}
	}
	// The zero name and value are refused.
	f, _ := files(t)
	if _, err := f.Set(Name{}, value(t, marked), anyVersion); !errors.Is(err, ErrBadName) {
		t.Fatal(err)
	}
	if _, err := f.Set(name(t, "model/anthropic"), Value{}, anyVersion); !errors.Is(err, ErrBadValue) {
		t.Fatal(err)
	}
}

// Set, Status, List and Remove: names, times, who and versions; the file is
// the owner's only; the record holds the change and no value.
func TestFilesSetStatusRemove(t *testing.T) {
	f, rec := files(t)
	n := name(t, "model/anthropic")
	by := json.RawMessage(`{"kind":"person","key_name":"laptop"}`)
	if s, err := f.Status(n); err != nil || s.Set {
		t.Fatalf("before: %+v %v", s, err)
	}
	s, err := f.Set(n, value(t, "  "+marked+"\n"), Write{By: by, Expect: Expect{None: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !s.Set || s.Version == "" || s.Source != SourceControl || string(s.SetBy) != string(by) || s.SetAt.IsZero() {
		t.Fatalf("status %+v", s)
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", s, s), marked) {
		t.Fatal("the status shows the value")
	}
	fi, err := os.Stat(f.file(n))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file %v %v", fi, err)
	}
	if di, err := os.Stat(f.Dir); err != nil || di.Mode().Perm() != 0o700 {
		t.Fatalf("folder %v %v", di, err)
	}
	if len(*rec) != 1 || (*rec)[0].Kind != ChangeSet || (*rec)[0].Name != n || (*rec)[0].Version != s.Version || string((*rec)[0].By) != string(by) {
		t.Fatalf("record %+v", *rec)
	}
	if b, _ := json.Marshal(*rec); strings.Contains(string(b), marked) {
		t.Fatal("the record holds the value")
	}
	// A second new-only set is refused; a stale version is refused; the
	// current one is taken.
	if _, err := f.Set(n, value(t, marked+"2"), Write{Expect: Expect{None: true}}); !errors.Is(err, ErrChanged) {
		t.Fatalf("new-only over a kept one: %v", err)
	}
	if _, err := f.Set(n, value(t, marked+"2"), Write{Expect: Expect{Version: "0000"}}); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale: %v", err)
	}
	if _, err := f.Set(n, value(t, marked+"2"), Write{}); !errors.Is(err, ErrNoExpect) {
		t.Fatalf("no expect: %v", err)
	}
	s2, err := f.Set(n, value(t, marked+"2"), Write{Expect: Expect{Version: s.Version}})
	if err != nil || s2.Version == s.Version {
		t.Fatalf("set again: %+v %v", s2, err)
	}
	list, err := f.List()
	if err != nil || len(list) != 1 || list[0].Name != n || list[0].Version != s2.Version {
		t.Fatalf("list %+v %v", list, err)
	}
	// Remove names the version; a stale one is refused; none kept is no
	// error and records nothing.
	if err := f.Remove(n, Write{Expect: Expect{Version: s.Version}}); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale remove: %v", err)
	}
	if err := f.Remove(n, Write{By: by, Expect: Expect{Version: s2.Version}}); err != nil {
		t.Fatal(err)
	}
	if got := (*rec)[len(*rec)-1]; got.Kind != ChangeRemoved || got.Name != n || string(got.By) != string(by) {
		t.Fatalf("record %+v", got)
	}
	before := len(*rec)
	if err := f.Remove(n, anyVersion); err != nil || len(*rec) != before {
		t.Fatalf("remove of none: %v, %d records", err, len(*rec)-before)
	}
	if list, _ := f.List(); len(list) != 0 {
		t.Fatalf("list after remove %+v", list)
	}
}

// A change whose record cannot be written is undone: the old value stays,
// and a new name leaves no file.
func TestFilesUnrecordedChangeIsUndone(t *testing.T) {
	f, _ := files(t)
	n := name(t, "model/openai")
	s, err := f.Set(n, value(t, marked), anyVersion)
	if err != nil {
		t.Fatal(err)
	}
	f.Record = func(Change) error { return errors.New("store full") }
	if _, err := f.Set(n, value(t, marked+"new"), anyVersion); !errors.Is(err, ErrNotRecorded) {
		t.Fatalf("set: %v", err)
	}
	if got, _ := f.Status(n); got.Version != s.Version {
		t.Fatalf("the old secret was not kept: %+v", got)
	}
	if err := f.Remove(n, anyVersion); !errors.Is(err, ErrNotRecorded) {
		t.Fatalf("remove: %v", err)
	}
	if got, _ := f.Status(n); got.Version != s.Version {
		t.Fatalf("the removed secret was not put back: %+v", got)
	}
	other := name(t, "model/gemini")
	if _, err := f.Set(other, value(t, marked), anyVersion); !errors.Is(err, ErrNotRecorded) {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.file(other)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a new name left its file: %v", err)
	}
	f.Record = nil
	if _, err := f.Set(other, value(t, marked), anyVersion); !errors.Is(err, ErrNotRecorded) {
		t.Fatalf("a store with no record took a change: %v", err)
	}
}

// Use puts the value on a call to the entry's host only, in place of the
// stand-in, and never into a home.
func TestFilesUseHeaderHostOnly(t *testing.T) {
	f, _ := files(t)
	n := name(t, "model/anthropic")
	if _, err := f.Set(n, value(t, marked), anyVersion); err != nil {
		t.Fatal(err)
	}
	call := func(url string) *http.Request {
		r, err := http.NewRequest("POST", url, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer stand-in")
		return r
	}
	for _, c := range []struct {
		url, host string
		req       func(*http.Request)
	}{
		{"https://evil.example/v1/messages", "api.anthropic.com", nil},
		{"https://api.anthropic.com.evil.example/v1/messages", "api.anthropic.com", nil},
		{"https://api.anthropic.com:8443/v1/messages", "api.anthropic.com", nil},
		{"https://api.anthropic.com/v1/messages", "", nil},
		{"https://api.anthropic.com/v1/messages", "api.anthropic.com", func(r *http.Request) { r.Host = "evil.example" }},
	} {
		r := call(c.url)
		if c.req != nil {
			c.req(r)
		}
		err := f.Use(n, Header{Req: r, Host: c.host, Name: "X-Api-Key"})
		var m *Missing
		if !errors.As(err, &m) {
			t.Errorf("%s for %q: %v, want refused", c.url, c.host, err)
		}
		if strings.Contains(fmt.Sprint(r.Header), marked) {
			t.Errorf("%s: the value went on the call", c.url)
		}
	}
	if err := f.Use(n, Header{Host: "api.anthropic.com"}); err == nil {
		t.Fatal("a sink with no call took the value")
	}
	r := call("https://API.anthropic.com/v1/messages")
	if err := f.Use(n, Header{Req: r, Host: "api.anthropic.com", Name: "X-Api-Key"}); err != nil {
		t.Fatal(err)
	}
	if r.Header.Get("X-Api-Key") != marked || r.Header.Get("Authorization") != "" {
		t.Fatalf("headers %v", r.Header.Get("Authorization"))
	}
	r = call("http://127.0.0.1:9/v1")
	if err := f.Use(n, Header{Req: r, Host: "127.0.0.1:9"}); err != nil || r.Header.Get("Authorization") != "Bearer "+marked {
		t.Fatalf("bearer: %v", err)
	}
	var env []string
	if err := f.Use(n, Home{Dir: t.TempDir(), Env: &env, Tool: "codex"}); err == nil || len(env) != 0 {
		t.Fatalf("control's store filled a home: %v %v", err, len(env))
	}
	var m *Missing
	if err := f.Use(name(t, "model/xai"), Header{Req: call("https://api.x.ai/v1"), Host: "api.x.ai"}); !errors.As(err, &m) || strings.Contains(m.Why, marked) {
		t.Fatalf("not set: %v", err)
	}
}

// A change whose record fails and whose undo fails too says so: it never
// answers that nothing changed (review t_4d53537a56f00bca).
func TestFilesUndoThatFailsSaysSo(t *testing.T) {
	f, _ := files(t)
	n := name(t, "model/openai")
	if _, err := f.Set(n, value(t, marked), anyVersion); err != nil {
		t.Fatal(err)
	}
	dir := f.Dir
	// A path below a file: no undo can write or remove there.
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.Record = func(Change) error {
		f.Dir = filepath.Join(blocked, "secrets")
		return errors.New("store full")
	}
	if err := f.Remove(n, anyVersion); !errors.Is(err, ErrNotUndone) {
		t.Fatalf("remove: %v, want ErrNotUndone", err)
	}
	f.Dir = dir
	if _, err := f.Set(name(t, "model/gemini"), value(t, marked), anyVersion); !errors.Is(err, ErrNotUndone) {
		t.Fatalf("set: %v, want ErrNotUndone", err)
	}
}

// A change holds the store's write lock while its record is written, so
// Status, List and Use, which take its read lock, wait for it (review
// t_4d53537a56f00bca). It checks the writer's side only: that each reader
// takes the read lock is read in the code, not tested here.
func TestFilesReadsWaitForTheRecord(t *testing.T) {
	f, _ := files(t)
	held := false
	f.Record = func(Change) error {
		if f.mu.TryRLock() {
			f.mu.RUnlock()
			return nil
		}
		held = true
		return nil
	}
	if _, err := f.Set(name(t, "model/openai"), value(t, marked), anyVersion); err != nil {
		t.Fatal(err)
	}
	if !held {
		t.Fatal("a read could run while the change was being recorded")
	}
}

// A file under a secret's name that is not a regular file is unusable and
// never opened, so it blocks nothing (review t_4d53537a56f00bca).
func TestFilesOddFileIsUnusable(t *testing.T) {
	f, _ := files(t)
	n := name(t, "model/openai")
	if err := os.MkdirAll(f.file(n), 0o700); err != nil {
		t.Fatal(err)
	}
	if s, err := f.Status(n); err != nil || !s.Unusable || s.Set {
		t.Fatalf("status %+v %v", s, err)
	}
	if l, err := f.List(); err != nil || len(l) != 1 || !l[0].Unusable {
		t.Fatalf("list %+v %v", l, err)
	}
	big := name(t, "model/xai")
	if err := os.WriteFile(f.file(big), make([]byte, maxKept+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := f.Status(big); err != nil || !s.Unusable {
		t.Fatalf("a large file: %+v %v", s, err)
	}
}

// A file under a secret's name that was never read (too large, or no
// regular file) is put back whole when a change of it is undone, and is
// gone only once a change is recorded (review t_683d4209c3fad2e0).
func TestFilesUndoKeepsAnUnreadFile(t *testing.T) {
	f, _ := files(t)
	n := name(t, "model/xai")
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte("x"), maxKept+1)
	if err := os.WriteFile(f.file(n), big, 0o600); err != nil {
		t.Fatal(err)
	}
	record := f.Record
	f.Record = func(Change) error { return errors.New("store full") }
	if err := f.Remove(n, anyVersion); !errors.Is(err, ErrNotRecorded) {
		t.Fatalf("remove: %v", err)
	}
	if _, err := f.Set(n, value(t, marked), anyVersion); !errors.Is(err, ErrNotRecorded) {
		t.Fatalf("set: %v", err)
	}
	if b, err := os.ReadFile(f.file(n)); err != nil || !bytes.Equal(b, big) {
		t.Fatalf("the unread file was not put back whole: %v", err)
	}
	f.Record = record
	if _, err := f.Set(n, value(t, marked), anyVersion); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.Status(n); !s.Set {
		t.Fatalf("status %+v", s)
	}
	entries, _ := os.ReadDir(f.Dir)
	if len(entries) != 1 {
		t.Fatalf("files left in the folder: %v", entries)
	}
}

// leftovers are the files in f.Dir that are no secret's: set aside, or
// never installed.
func leftovers(t *testing.T, f *Files) []string {
	t.Helper()
	entries, err := os.ReadDir(f.Dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	return out
}

// stopAt makes a change stop at step, as a process stopped there would: it
// goes no further, and the folder is left as that step found it.
type stopped struct{}

func stopAt(f *Files, step string) {
	f.pause = func(s string) {
		if s == step {
			panic(stopped{})
		}
	}
}

func cutShort(t *testing.T, change func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != (stopped{}) {
			t.Fatalf("the change was not stopped where asked: %v", r)
		}
	}()
	change()
}

// A set stopped before its new value is installed leaves the old secret in
// place under its name; the next start removes what it left (review
// t_a1346695b5aa7f98: the old file was moved aside first, and a stop there
// left the name with no secret).
func TestFilesSetStoppedKeepsTheOld(t *testing.T) {
	f, _ := files(t)
	n := name(t, "model/anthropic")
	s, err := f.Set(n, value(t, marked), anyVersion)
	if err != nil {
		t.Fatal(err)
	}
	stopAt(f, "install")
	cutShort(t, func() { _, _ = f.Set(n, value(t, marked+"new"), anyVersion) })
	// A new start of control on the same folder.
	again := &Files{Dir: f.Dir, Record: f.Record}
	if got, err := again.Status(n); err != nil || got.Version != s.Version {
		t.Fatalf("after a stopped set: %+v %v, want the old version %s", got, err, s.Version)
	}
	if err := again.Tidy(); err != nil {
		t.Fatal(err)
	}
	if l := leftovers(t, again); len(l) != 0 {
		t.Fatalf("start left %v", l)
	}
	if got, _ := again.Status(n); got.Version != s.Version {
		t.Fatalf("tidy changed the secret: %+v", got)
	}
}

// A remove whose record is stored but whose old file cannot be deleted says
// so, and the next change, or the next start, deletes it (review
// t_a1346695b5aa7f98: it answered success and left the value in a hidden
// file for good).
func TestFilesRemoveSaysWhenItCannotClean(t *testing.T) {
	f, _ := files(t)
	// The folder can no longer be written once the remove is recorded and
	// its old file marked so.
	f.pause = func(step string) {
		if step == "drop" {
			if err := os.Chmod(f.Dir, 0o500); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(func() { _ = os.Chmod(f.Dir, 0o700) })
	for i, retry := range []func() error{
		// The next change: a remove of a name with nothing kept.
		func() error { return f.Remove(name(t, "model/none"), anyVersion) },
		// The next start.
		func() error { return (&Files{Dir: f.Dir}).Tidy() },
	} {
		n := name(t, "model/openai")
		if _, err := f.Set(n, value(t, marked), anyVersion); err != nil {
			t.Fatal(err)
		}
		err := f.Remove(n, anyVersion)
		if !errors.Is(err, ErrNotCleaned) || strings.Contains(err.Error(), marked) {
			t.Fatalf("%d: remove: %v, want ErrNotCleaned", i, err)
		}
		if s, _ := f.Status(n); s.Set {
			t.Fatalf("%d: the secret is still set", i)
		}
		if err := os.Chmod(f.Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if l := leftovers(t, f); len(l) != 1 {
			t.Fatalf("%d: leftovers %v, want the one file set aside", i, l)
		}
		if err := retry(); err != nil {
			t.Fatalf("%d: retry: %v", i, err)
		}
		if l := leftovers(t, f); len(l) != 0 {
			t.Fatalf("%d: the retry left %v", i, l)
		}
	}
}

// A remove stopped after its file is moved aside and before its record
// keeps that file at the next start, and the start logs it by name and
// store, never the value (his ruling 2026-12-18: keep data; before it, the
// start deleted the secret's only copy).
func TestFilesRemoveStoppedKeepsTheCopy(t *testing.T) {
	f, rec := files(t)
	n := name(t, "model/openai")
	if _, err := f.Set(n, value(t, marked), anyVersion); err != nil {
		t.Fatal(err)
	}
	before := len(*rec)
	stopAt(f, "record")
	cutShort(t, func() { _ = f.Remove(n, anyVersion) })
	if len(*rec) != before {
		t.Fatal("the stopped remove was recorded")
	}
	var logs []string
	again := &Files{Dir: f.Dir, Record: f.Record, Logf: func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }}
	if err := again.Tidy(); err != nil {
		t.Fatal(err)
	}
	l := leftovers(t, again)
	if len(l) != 1 || !strings.HasPrefix(l[0], removingPrefix+"model.openai.") {
		t.Fatalf("the copy was not kept: %v", l)
	}
	b, err := os.ReadFile(filepath.Join(again.Dir, l[0]))
	if err != nil || !strings.Contains(string(b), marked) {
		t.Fatalf("the kept copy is not whole: %v", err)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "name=model/openai") || !strings.Contains(logs[0], "store=control") ||
		!strings.Contains(logs[0], "a remove did not finish, so its old file is kept") ||
		!strings.Contains(logs[0], "GET /api/v0/secrets") ||
		!strings.Contains(logs[0], "delete the file") || strings.Contains(logs[0], marked) {
		t.Fatalf("log %q", logs)
	}
	// A later change keeps it too.
	if _, err := again.Set(name(t, "model/gemini"), value(t, marked), Write{Expect: Expect{None: true}}); err != nil {
		t.Fatal(err)
	}
	if l := leftovers(t, again); len(l) != 1 {
		t.Fatalf("a later change did not keep it: %v", l)
	}
}

// A remove recorded whose old file cannot even be marked as recorded says
// so, and the copy is kept, never deleted at a start.
func TestFilesRemoveUnmarkedIsKept(t *testing.T) {
	f, _ := files(t)
	record := f.Record
	f.Record = func(c Change) error {
		if err := record(c); err != nil {
			return err
		}
		if c.Kind == ChangeRemoved {
			if err := os.Chmod(f.Dir, 0o500); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	}
	t.Cleanup(func() { _ = os.Chmod(f.Dir, 0o700) })
	n := name(t, "model/openai")
	if _, err := f.Set(n, value(t, marked), anyVersion); err != nil {
		t.Fatal(err)
	}
	if err := f.Remove(n, anyVersion); !errors.Is(err, ErrNotCleanedKept) || strings.Contains(err.Error(), marked) {
		t.Fatalf("remove: %v, want ErrNotCleanedKept", err)
	}
	if err := os.Chmod(f.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var logs []string
	start := &Files{Dir: f.Dir, Logf: func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }}
	if err := start.Tidy(); err != nil {
		t.Fatal(err)
	}
	if l := leftovers(t, f); len(l) != 1 || !strings.HasPrefix(l[0], removingPrefix) {
		t.Fatalf("leftovers %v, want the copy kept", l)
	}
	// The remove was recorded: the log says it did not finish, never that
	// it was not recorded, and never the value.
	if len(logs) != 1 || !strings.Contains(logs[0], "name=model/openai") ||
		!strings.Contains(logs[0], "a remove did not finish, so its old file is kept") ||
		!strings.Contains(logs[0], "GET /api/v0/secrets") ||
		strings.Contains(logs[0], "before its record") || strings.Contains(logs[0], marked) {
		t.Fatalf("log %q", logs)
	}
}
