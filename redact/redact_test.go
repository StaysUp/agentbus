package redact

import (
	"strings"
	"testing"
)

// Every key here is made up, in the shape of a real one.

// Ordinary text, ids, hashes, a commit, blockchain addresses and a
// transaction signature pass unchanged: whole, never cut.
func TestOrdinaryTextPassesUnchanged(t *testing.T) {
	for _, s := range []string{
		"Error: the token expired",
		"Basic authentication failed for this user",
		"request failed with status 401: invalid x-api-key",
		"Your credit balance is too low to access the Anthropic API.",
		"Rate limit reached for gpt-x in organization org-FAKE on tokens per min.",
		"the agent exited with code 2 and wrote no reason to its error output",
		"overloaded_error: Overloaded",
		"end_turn",
		// Linux Mint's XApp, not a Slack app-level token: those are xapp-1-...
		"/usr/libexec/xapp-sn-watcher failed to start",
		"unable to locate package xapp-gtk3-module",
		"invalid xapp-descriptor.json",
		"turn t_0123456789abcdef in session s_0123456789abcdef of workspace ws_3bb47fa82f20e47b",
		"event evt_tn_job_0123456789abcdef, folder fld_0123456789abcdef, machine con_0123456789abcdef",
		"sha256 e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"commit 35840a5f0c3e8b1d2a4f6e7c9b0a1d2e3f4a5b6c on main",
		"changeset 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
		"Ethereum address 0xdAC17F958D2ee523a2206206994597C13D831ec7",
		"Solana address TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA",
		"signature 5VERv8NMvzbJMEkV8xnrLkEaWRtSz9CosKDYjCJjBRnbJLgp8uirBgmQpjKhoR4tjF3ZpRzrFmBV6UjKdiSZkQUW",
		"the task-runner-0123456789abcdef0123 and disk-image-0123456789abcdef0123 stopped",
		"abr_copy abr_placeholder",
		"GET https://api.example.com:8443/v1/models failed",
		"a long word: Pneumonoultramicroscopicsilicovolcanoconiosis",
		"request rejected: max_tokens=4096 is more than this model allows",
		"cli run --max-tokens 4096 rejected",
		"usage: input_tokens: 5, output_tokens: 1",
		"Bearer tokens and Basic authentication are both refused",
		`Bearer "tokens" and Basic "authentication" are both refused`,
		"-----BEGIN CERTIFICATE-----\nMIIDdzCCAl+gAwIBAgIEAgAAuTANBgkqhkiG9w0BAQUFADBaMQswCQYDVQQGEwJJ\n-----END CERTIFICATE-----",
		"-----BEGIN PUBLIC KEY-----\nMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA\n-----END PUBLIC KEY-----",
		"the key file must hold a PEM private key",
		"upload failed for pypi-release-candidate-2026-build",
		"",
	} {
		if got := String(s); got != s {
			t.Errorf("changed:\n in  %q\n got %q", s, got)
		}
	}
}

// A value the caller knows is secret is hidden wherever it is, but not one
// too short to tell from a word.
func TestHidesKnownValues(t *testing.T) {
	main := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b856"
	got := String("token "+main+" refused, and abc too", main, "abc")
	if got != "token "+Marker+" refused, and abc too" {
		t.Fatalf("got %q", got)
	}
}

// A cut ends at a space, so no part of a key is kept: the cut-off end of a
// key is no known value.
func TestCutKeepsNoPartWord(t *testing.T) {
	key := "AIzaSyFAKEfake0123456789FAKEfake01234"
	msg := strings.Repeat("x ", 500) + key
	got := Cut(msg, 1024)
	if strings.Contains(got, "AIza") || !strings.HasSuffix(got, "x (cut)") || len(got) > 1024+len(" (cut)") {
		t.Fatalf("cut %q", got[len(got)-40:])
	}
	if Cut("short", 1024) != "short" {
		t.Fatal("a short message changed")
	}
	if got := Cut(strings.Repeat("k", 2000), 1024); got != " (cut)" {
		t.Fatalf("one long word: %q", got)
	}
	if got := Cut(strings.Repeat("é", 600), 1023); strings.ContainsRune(got, '\uFFFD') {
		t.Fatalf("cut inside a character: %q", got)
	}
	if got := CutStart("FAKEfake0123 refused\nnext", true); got != " refused\nnext" {
		t.Fatalf("cut start %q", got)
	}
	if got := CutStart("whole text", false); got != "whole text" {
		t.Fatalf("uncut start %q", got)
	}
}

// CodeRabbit (round 4): only a name whose last word says it carries a
// credential does, so a person's name, a socket path or a URL is never
// remembered and hidden wherever it appears.
func TestSecretName(t *testing.T) {
	for name, want := range map[string]bool{
		"OPENAI_API_KEY": true, "ANTHROPIC_AUTH_TOKEN": true, "GITHUB_TOKEN": true, "DB_PASSWORD": true,
		"X-Api-Key": true, "Ocp-Apim-Subscription-Key": true, "Proxy-Authorization": true, "Cookie": true, "key": true,
		"GIT_AUTHOR_NAME": false, "SSH_AUTH_SOCK": false, "API_KEY_FILE": false, "X-Auth-Request-Redirect": false,
		"KEYMAP": false, "XKB_DEFAULT_LAYOUT": false, "": false,
		// Codex round 4, #7: a path to a file of credentials.
		"GOOGLE_APPLICATION_CREDENTIALS": false, "AWS_SHARED_CREDENTIALS_FILE": false,
		// #564: a passphrase is a secret as a password is; a file of one is not.
		"SSH_PASSPHRASE": true, "X-Passphrase": true, "GPG_PASSPHRASE_FILE": false,
	} {
		if got := SecretName(name); got != want {
			t.Errorf("SecretName(%q) = %v, want %v", name, got, want)
		}
	}
}

// What an agent or a tool prints itself is recorded as it prints it: nothing is
// hidden for how it looks or for the words before it. Only a value this process
// handled and AgentBus's own keys are. Made up.
func TestNothingIsHiddenByItsLook(t *testing.T) {
	for _, s := range []string{
		"invalid x-api-key sk-ant-api03-FAKEfake0123456789FAKEfake",
		"Bad credentials ghp_FAKEfake0123456789FAKEfake0123456789",
		"mysql --password FAKEpass0123 failed",
		`{"token":"FAKEvalue0123456789","title":"second"}`,
		"refused Authorization: Bearer FAKEbearer0123456789",
		"connect postgres://alice:FAKEpass0123@db.example/app refused",
		"-----BEGIN PRIVATE KEY-----\nMIIEFAKE\n-----END PRIVATE KEY-----\nthe key could not be read",
	} {
		if got := String(s); got != s {
			t.Errorf("String(%q) = %q", s, got)
		}
	}
	for _, own := range []string{"abq_", "abe_", "abr_", "abt_", "abs_", "abm_", "abp_"} {
		if got := String("made " + own + "0123456789abcdef0123456789abcdef here"); got != "made "+Marker+" here" {
			t.Errorf("%s: %q", own, got)
		}
	}
}
