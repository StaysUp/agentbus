package gateway

import (
	"encoding/base64"
	"github.com/staysup/agentbus/tokenshape"
	"net/http"
	"runtime"
	"strings"
	"testing"
)

// spread puts sep inside b's base64 every n characters, as a person or a
// MIME writer might wrap it.
func spread(b, sep string, n int) string {
	var s strings.Builder
	for i := 0; i < len(b); i += n {
		if i > 0 {
			s.WriteString(sep)
		}
		s.WriteString(b[i:min(i+n, len(b))])
	}
	return s.String()
}

// A Basic credential whose base64 holds whitespace is read as a decoder
// reads it, whitespace skipped: one that carries a key of AgentBus is
// refused like the plain form, and an ordinary one still goes (reported
// privately, 2026-12-21: the spaced form was decoded only in fragments).
func TestBasicWithWhitespaceInsideItsBase64(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	refuse := func(v string) string {
		req, _ := http.NewRequest("POST", "https://vendor.example/v1/messages", nil)
		req.Header["Authorization"] = []string{v}
		return vendorRefused(req, true)
	}
	for _, tok := range []string{tokenshape.PersonTokenPrefix + "0123456789abcdef", tokenshape.TokenPrefix + "Zq9_x-0123456789"} {
		for _, data := range []string{"user:" + tok, tok + ":", tok + ":x", "a-long-user-name:" + tok} {
			enc := b64(data)
			if why := refuse("Basic " + enc); why != vendorAgentBusToken {
				t.Fatalf("plain %q: %q, want refused", data, why)
			}
			for _, c := range []struct{ name, sep string }{
				{"a space", " "}, {"spaces", "   "}, {"a tab", "\t"},
				{"a line break", "\n"}, {"CRLF", "\r\n"}, {"CRLF and a space", "\r\n "},
				{"a form feed", "\f"}, {"a vertical tab", "\v"},
			} {
				for _, n := range []int{1, 2, 3, 4, 5, 7} {
					for _, v := range []string{
						"Basic " + spread(enc, c.sep, n),
						"Basic" + c.sep + spread(enc, c.sep, n),
						"Bearer vendor-key, Basic " + spread(enc, c.sep, n),
						"Basic " + spread(enc, c.sep, n) + ", Bearer vendor-key",
						"session=" + spread(enc, c.sep, n),
					} {
						if why := refuse(v); why != vendorAgentBusToken {
							t.Errorf("%s every %d in %q: %q, want refused", c.name, n, v, why)
						}
					}
				}
			}
		}
	}
	// Ordinary credentials, spaced or not, still go; and so does one that
	// names a prefix inside a field, which is no key.
	for _, v := range []string{
		"Basic " + b64("user:password"),
		"Basic " + spread(b64("user:password"), " ", 4),
		"Basic " + spread(b64("user:password"), "\r\n", 3),
		"Basic " + spread(b64("alice:s3cr3t-with:colons"), "\t", 5),
		"Bearer sk-ant-oat01-FAKE abcd efgh",
		"Basic " + b64("user:not abp_ a key"),
	} {
		if why := refuse(v); why != "" {
			t.Errorf("%q: %q, want sent", v, why)
		}
	}
}

// The same, read as the most lenient common decoders read base64: Python's
// b64decode skips every byte outside the alphabet, Node's Buffer.from every
// byte but base64url's '-' and '_' too. A key's Basic credential with any
// such byte inside its base64, in base64url, or after "basic+" (a query's
// space) with the key as the user, is refused; ordinary credentials of the
// same shapes still go.
func TestBasicReadAsLenientDecodersRead(t *testing.T) {
	std := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	url := func(s string) string { return base64.URLEncoding.EncodeToString([]byte(s)) }
	refuse := func(v string) string {
		req, _ := http.NewRequest("POST", "https://vendor.example/v1/messages", nil)
		req.Header["Authorization"] = []string{v}
		return vendorRefused(req, false) // whether it carries one is not asked here
	}
	shapes := func(data string) []string {
		enc := std(data)
		var vs []string
		for _, sep := range []string{".", "-", "_", "!", "%", "~", "\x00", "é", ":", "@", " . "} {
			for _, n := range []int{1, 2, 3, 4, 5, 7} {
				for _, f := range []string{"Basic %s", "Bearer vendor-key, Basic %s", "Basic %s, Bearer vendor-key", "session=%s"} {
					vs = append(vs, strings.Replace(f, "%s", spread(enc, sep, n), 1))
				}
			}
		}
		for _, f := range []string{"basic+%s", "Basic+%s", "Basic+++%s", "basic++%s, Bearer vendor-key", "Basic %s"} {
			vs = append(vs, strings.Replace(f, "%s", enc, 1), strings.Replace(f, "%s", spread(enc, ".", 3), 1),
				strings.Replace(f, "%s", url(data), 1))
		}
		return vs
	}
	// "\xfb\xff\xfe" makes base64 with '+' and '/', so base64url's differs.
	for _, tok := range []string{tokenshape.PersonTokenPrefix + "0123456789abcdef", tokenshape.TokenPrefix + "Zq9_x-0123456789"} {
		for _, data := range []string{tok + ":", tok + ":x", "user:" + tok, "\xfb\xff\xfe:" + tok, tok + ":\xfb\xff\xfe"} {
			for _, v := range shapes(data) {
				if why := refuse(v); why != vendorAgentBusToken {
					t.Errorf("%q (%q): %q, want refused", v, data, why)
				}
			}
		}
	}
	for _, data := range []string{"user:password", "alice:s3cr3t-with:colons", "\xfb\xff\xfe:abc", "abp:_x", "user:abp"} {
		for _, v := range shapes(data) {
			if why := refuse(v); why != "" {
				t.Errorf("%q (%q): %q, want sent", v, data, why)
			}
		}
	}
	for _, v := range []string{
		"Bearer sk-ant-api03-abc_def-ghi_jkl-mno",
		"Bearer " + url("\xfb\xff\xfe-vendor-key"),
		"Basic+" + url("user:password"),
	} {
		if why := refuse(v); why != "" {
			t.Errorf("%q: %q, want sent", v, why)
		}
	}
}

// tokenshape.Forms allocates in proportion to a value, however many places it is
// decoded from (review, 2026-12-21: each place copied the rest of its field,
// so a value of n places cost n² bytes). "A." decodes to zero bytes, one
// field with no ':', and each '.' is a place: no token ends a search early.
func TestValueFormsAllocatesLinearly(t *testing.T) {
	bytesFor := func(n int) uint64 {
		v := "Basic " + strings.Repeat("A.", n)
		best := ^uint64(0)
		for range 5 {
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			if forms := tokenshape.Forms(v); len(forms) != 1 {
				t.Fatalf("read %d forms of %d bytes of zeros", len(forms), n)
			}
			runtime.ReadMemStats(&after)
			best = min(best, after.TotalAlloc-before.TotalAlloc)
		}
		return best
	}
	small, large := bytesFor(4000), bytesFor(16000)
	// Linear work makes four times the value cost about four times the
	// bytes; quadratic, sixteen.
	if large > 6*small {
		t.Errorf("4,000 places allocate %d bytes, 16,000 allocate %d: %.1f times, want about 4",
			small, large, float64(large)/float64(small))
	}
	if per := large / 16000; per > 2000 {
		t.Errorf("16,000 places allocate %d bytes, %d a place", large, per)
	}
}
