package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTextHidesToTheEndOfAValueOfJSON(t *testing.T) {
	const key = "sk-ant-abcdefghijklmnop"
	const list = `[{"n":1,"title":"credentials: skip two tests"},{"n":2,"title":"second"}]`
	const hidden = `[{"n":1,"title":"credentials: [hidden]"},{"n":2,"title":"second"}]`
	for _, c := range []struct{ name, in, want string }{
		{"a label in one entry leaves the next", list, hidden},
		{"after a line of text", "2 found\n" + list + "\nthat is all", "2 found\n" + hidden + "\nthat is all"},
		{"two documents", `{"token":"abc","n":1}` + "\n" + `{"n":2,"title":"kept"}`, `{"token":"[hidden]","n":1}` + "\n" + `{"n":2,"title":"kept"}`},
		{"on lines of its own", "{\n  \"password\" : \"x y\",\n  \"n\": 1\n}", "{\n  \"password\" : \"[hidden]\",\n  \"n\": 1\n}"},
		{"a header in a body", `{"body":"send\nAuthorization: Bearer abc\nand more","state":"open"}`,
			`{"body":"send\nAuthorization: [hidden]","state":"open"}`},
		{"a number", `{"password":1234,"id":1234}`, `{"password":"[hidden]","id":1234}`},
		{"an object, its keys too", `{"api_keys":{"live_opaque":true,"b":[{}]},"id":7}`, `{"api_keys":"[hidden]","id":7}`},
		{"a list, once", `{"passwords":[1,1,1],"id":7}`, `{"passwords":"[hidden]","id":7}`},
		{"names that are no secret's", `{"key":"PROJ-12","max_tokens":5,"title":"key: rotate","body":"foreign_key: users\nmore"}`,
			`{"key":"PROJ-12","max_tokens":5,"title":"key: rotate","body":"foreign_key: users\nmore"}`},
		{"a known shape anywhere, a key's name too", `{"a":["x ` + key + ` y"],"` + key + `":1}`, `{"a":["x [hidden] y"],"[hidden]":1}`},
		{"JSON a string holds", `{"text":"{\"api_key\":\"abc\"}","id":1}`, `{"text":"{\"api_key\":[hidden]","id":1}`},
		{"an escape a secret starts in", `[{"body":"Bearer \nabcdefgh1234"},{"title":"x \\npm_012345678901234567890123456789"},{"n":2}]`,
			`[{"body":"Bearer [hidden]"},{"title":"x \\[hidden]"},{"n":2}]`},
		{"space and escapes stay", " [ \"a\\u0041\" , 1.50 ]\n", " [ \"a\\u0041\" , 1.50 ]\n"},
	} {
		got := Text(c.in)
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
		if json.Valid([]byte(c.in)) && !json.Valid([]byte(got)) {
			t.Errorf("%s: no longer JSON: %s", c.name, got)
		}
		if again := Text(got); again != got { // a local answer is hidden by the runner and by control
			t.Errorf("%s: a second pass changes it to %s", c.name, again)
		}
	}
}

// What String hides across strings and parts, Text does.
func TestTextHidesWhatRunsOverStrings(t *testing.T) {
	const secret = "MIIEsecretbody"
	for _, s := range []string{
		"-----BEGIN PRIVATE KEY-----\n" + secret + "\n-----END PRIVATE KEY-----",
		`["-----BEGIN PRIVATE KEY-----","` + secret + `","-----END PRIVATE KEY-----"]`,
		`{"a":"-----BEGIN PRIVATE KEY-----","b":"` + secret + `"}`,
		"password:\n" + secret,
		"password:\n" + `{"v":"` + secret + `"}`,
		`["password:","` + secret + `"]`,
		`{"name":"password: ","value":"` + secret + `"}`,
		`{"name":"password:\n","value":"` + secret + `"}`,
		`{"password: x":"` + secret + `"}`,
		`{"title":"password: a \" ` + secret + `"}`,
	} {
		for _, got := range []string{Text(s), Text(Text(s))} {
			if strings.Contains(got, secret) {
				t.Errorf("%s\n gives %s", s, got)
			}
		}
	}
}

func TestTextThatIsNoJSONIsAString(t *testing.T) {
	for _, s := range []string{"", "plain", "password: a b\nc", `[{"title":"token: x"`, `"token: x"`, "{} token: x", "[a] token: x\n{}", "a {\"token\":1,\"b\":2}",
		`["password: see below"](https://ex.com) after it`, `{"msg":"password: x"} on its line`, "[\n\"password: x\"\n] on its line\nand after"} {
		want := String(s)
		if want != s {
			want += "\n" + RestHidden
		}
		if got := Text(s); got != want {
			t.Errorf("Text(%q) = %q, want %q", s, got, want)
		}
	}
}

// A text hidden to its end says so (#827), once, however often it is read. One that
// lost no more than a value says nothing.
func TestTextSaysThatItIsCut(t *testing.T) {
	for _, c := range []struct {
		name, in, want string
		cut            bool
	}{
		{"a label", "PR 1: credentials: skip\nPR 2: second\n", "PR 1: credentials: [hidden]", true},
		{"a header", "X-Signature: abc\nbody", "X-Signature: [hidden]", true},
		{"a flag", "ran tool --token abc\nthen this", "ran tool --token [hidden]", true},
		{"a label on the line before JSON", "password: a\n" + `{"n":1}`, "password: [hidden]", true},
		{"JSON a string's last word cuts", `[{"title":"Rotate the credentials: "},{"title":"second"}]`, `[{"title":"Rotate the credentials: [hidden]`, true},
		{"a label's value in JSON", `[{"title":"credentials: a"},{"title":"second"}]`, `[{"title":"credentials: [hidden]"},{"title":"second"}]`, false},
		{"a private key with no end", "its file\n-----BEGIN PRIVATE KEY-----\nMIIE\nmore", "its file\n[hidden]", true},
		{"a private key", "-----BEGIN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----\nmore", "[hidden]\nmore", false},
		{"a key by its shape", "used sk-ant-abcdefghijklmnop", "used [hidden]", false},
		{"nothing after the label", "PR 1: first\ncredentials:", "PR 1: first\ncredentials:", false},
		{"no secret", "PR 1: first\nPR 2: second", "PR 1: first\nPR 2: second", false},
	} {
		want := c.want
		if c.cut {
			want += "\n" + RestHidden
		}
		got := Text(c.in)
		if got != want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, want)
		}
		if again := Text(got); again != got {
			t.Errorf("%s: a second pass changes it to %q", c.name, again)
		}
	}
	if got := String(RestHidden); got != RestHidden {
		t.Errorf("the line itself is hidden in: %q", got)
	}
}

// A field's name is read as JSON reads it, so one written with an escape says that a
// secret comes, as the same name without one does.
func TestTextReadsANameWrittenWithAnEscape(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"a string", `{"tok\u0065n":"a b","next":"kept"}`, `{"tok\u0065n":"[hidden]","next":"kept"}`},
		{"a string with a quote in it", `{"tok\u0065n":"a\"}, b","next":"kept"}`, `{"tok\u0065n":"[hidden]","next":"kept"}`},
		{"a number", `{"p\u0061ssword":1234,"id":1234}`, `{"p\u0061ssword":"[hidden]","id":1234}`},
		{"an object", `{"api\u005fkeys":{"live":"a","b":[1]},"id":7}`, `{"api\u005fkeys":"[hidden]","id":7}`},
		{"in a list, with white space", "2 found\n[ {\"\\u0074oken\" : \"a\"},\n {\"n\":2} ]", "2 found\n[ {\"\\u0074oken\" : \"[hidden]\"},\n {\"n\":2} ]"},
		{"a value a shape is in", `{"tok\u0065n":"x sk-ant-abcdefghijklmnop y","next":"kept"}`, `{"tok\u0065n":"[hidden]","next":"kept"}`},
		{"no secret in it", `{"tok\u0065n":null,"p\u0061ssword":"","next":"kept"}`, `{"tok\u0065n":null,"p\u0061ssword":"","next":"kept"}`},
		{"no secret's name", `{"titl\u0065":"a","max_tok\u0065ns":5}`, `{"titl\u0065":"a","max_tok\u0065ns":5}`},
	} {
		got := Text(c.in)
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
		if again := Text(got); again != got {
			t.Errorf("%s: a second pass changes it to %s", c.name, again)
		}
	}
}

// A field with a secret's name and no secret in it stays as it is: an agent can then tell
// a token that is not set from one it may not see.
func TestTextKeepsAValueThatHoldsNoSecret(t *testing.T) {
	const s = `{"token":null,"secret":false,"api_key":true,"password":"","secrets":[],"credentials":{ },"next":"kept"}`
	if got := Text(s); got != s {
		t.Errorf("got %s\nwant %s", got, s)
	}
	// One in a list or an object may be told from what is beside it, so that is hidden whole.
	if got, want := Text(`{"secrets":[null],"credentials":{"a":false}}`), `{"secrets":"[hidden]","credentials":"[hidden]"}`; got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}

func TestTextHidesWhatWasRemembered(t *testing.T) {
	const held = "held-value-of-this-process-1"
	Known.Remember(held)
	Known.RememberPair("Signature", ':', "p9q8r7")
	got := Text(`{"a":"x ` + held + `","Signature":"p9q8r7","b":"y"}`)
	if strings.Contains(got, held) || strings.Contains(got, "p9q8r7") || !strings.Contains(got, `"b":"y"`) {
		t.Errorf("got %s", got)
	}
}
