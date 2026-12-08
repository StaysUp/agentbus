package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/cost"
)

var fixture = filepath.Join("..", "..", "cost", "testdata", "litellm_fixture.json")

// fixturePrices is the fixture's two usable models as cost/table.go would
// write them, in USD per million tokens. The batch output and the 1-hour
// batch write are not in the fixture.
func fixturePrices() []cost.Price {
	return []cost.Price{
		{
			Vendor: cost.OpenAI, Model: "gpt-test",
			Tiers: map[cost.Tier]cost.Rates{
				cost.Standard: {cost.Input: 1, cost.Output: 4, cost.CacheRead: 0.1, cost.CacheWrite30m: 1.25, cost.CacheWrite12h: 2.5},
				cost.Fast:     {cost.Input: 2},
			},
			LongAbove: 200_000,
			LongTiers: map[cost.Tier]cost.Rates{cost.Standard: {cost.Input: 2, cost.Output: 8}},
		},
		{
			Vendor: cost.Anthropic, Model: "claude-test-1",
			Tiers: map[cost.Tier]cost.Rates{
				cost.Standard: {cost.Input: 3, cost.Output: 15, cost.CacheRead: 0.3, cost.CacheWrite5m: 3.75, cost.CacheWrite1h: 6},
				cost.Batch:    {cost.Input: 1.5, cost.Output: 7.5, cost.CacheWrite1h: 3},
				cost.Fast:     {cost.Input: 6, cost.Output: 30, cost.CacheRead: 0.6, cost.CacheWrite5m: 7.5, cost.CacheWrite1h: 12},
			},
			Residency: 1.1,
		},
	}
}

// check runs the tool and compares both outputs whole.
func check(t *testing.T, builtin *cost.Table, path, wantOut, wantErr string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if err := run(builtin, path, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != wantOut {
		t.Errorf("stdout:\n%s\nwant:\n%s", stdout.String(), wantOut)
	}
	if stderr.String() != wantErr {
		t.Errorf("stderr:\n%s\nwant:\n%s", stderr.String(), wantErr)
	}
}

func writeFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "prices.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Matching rates print nothing, though per-token prices round differently
// and the built-in table has rates the file leaves out.
func TestMatchPrintsNothing(t *testing.T) {
	check(t, cost.NewTable(fixturePrices()), fixture, "", "")
}

// Every kind of difference, by model, then tier, then class.
func TestDriftIsPrinted(t *testing.T) {
	prices := fixturePrices()
	gpt, claude := &prices[0], &prices[1]
	gpt.Tiers[cost.Standard][cost.CacheWrite12h] = 5
	delete(gpt.Tiers, cost.Fast)
	gpt.LongAbove = 272_000
	gpt.LongTiers[cost.Standard][cost.Output] = 6
	claude.Tiers[cost.Standard][cost.Input] = 4
	claude.Tiers[cost.Standard][cost.Output] = 20
	claude.Tiers[cost.Standard][cost.CacheRead] = 0.25
	claude.Tiers[cost.Standard][cost.CacheWrite5m] = 5
	claude.Tiers[cost.Batch][cost.Input] = 0
	claude.Residency = 0

	check(t, cost.NewTable(prices), fixture, `anthropic/claude-test-1 batch input: built-in $0, LiteLLM $1.5
anthropic/claude-test-1 standard cache_read: built-in $0.25, LiteLLM $0.3
anthropic/claude-test-1 standard cache_write_5m: built-in $5, LiteLLM $3.75
anthropic/claude-test-1 standard input: built-in $4, LiteLLM $3
anthropic/claude-test-1 standard output: built-in $20, LiteLLM $15
anthropic/claude-test-1 data residency: built-in none, LiteLLM 1.1x
openai/gpt-test fast input: built-in none, LiteLLM $2
openai/gpt-test standard cache_write_12h: built-in $5, LiteLLM $2.5
openai/gpt-test long context above: built-in 272000 tokens, LiteLLM 200000 tokens
openai/gpt-test long context standard output: built-in $6, LiteLLM $8
`, "")
}

// A file with one price at every length differs from a built-in long price.
func TestLongContextGone(t *testing.T) {
	path := writeFile(t, `{"gpt-test":{"litellm_provider":"openai","input_cost_per_token":1e-06}}`)
	check(t, cost.NewTable(fixturePrices()[:1]), path,
		"openai/gpt-test long context above: built-in 200000 tokens, LiteLLM none\n", "")
}

// The real built-in table against the fixture, which has none of its models:
// no difference, and every model named as not checked.
func TestModelsNotInTheFile(t *testing.T) {
	var want strings.Builder
	for _, name := range cost.Default().Models() {
		want.WriteString("pricecheck: " + name + ": not checked, the file has no usable entry\n")
	}
	check(t, cost.Default(), fixture, "", want.String())
}

func TestFileErrors(t *testing.T) {
	for _, tc := range []struct{ name, path, want string }{
		{"missing", filepath.Join(t.TempDir(), "absent.json"), "read price file"},
		{"malformed", writeFile(t, "{not json"), "parse price file"},
		{"empty", writeFile(t, ""), "parse price file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := run(cost.Default(), tc.path, &stdout, &stderr)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want one with %q", err, tc.want)
			}
			if stdout.Len() != 0 || stderr.Len() != 0 {
				t.Errorf("printed %q and %q, want nothing", stdout.String(), stderr.String())
			}
		})
	}
}
