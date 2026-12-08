// Command pricecheck prints where the built-in price table (cost/table.go)
// and a price file in LiteLLM's model_prices_and_context_window format
// disagree, one line per rate, in USD per million tokens. It prints nothing
// when they match. It only reports: check a difference against the vendor's
// pricing page, then edit the table by hand.
//
//	go run ./tools/pricecheck FILE
//
// Against LiteLLM's current file:
//
//	curl -fsSL https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json |
//		go run ./tools/pricecheck /dev/stdin
//
// Only what the file prices is compared. A rate it leaves out is unknown, not
// a difference: it has no batch price for Anthropic's 1-hour cache writes,
// for one (seen 2026-12-09). A built-in model it has no usable entry for is
// named on stderr, so a model that was not checked never passes for a match.
package main

import (
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/staysup/agentbus/cost"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: pricecheck FILE")
		os.Exit(2)
	}
	if err := run(cost.Default(), os.Args[1], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "pricecheck:", err)
		os.Exit(1)
	}
}

// run compares every model of builtin with the price file at path. The
// differences go to stdout, the models not checked to stderr.
func run(builtin *cost.Table, path string, stdout, stderr io.Writer) error {
	litellm, err := cost.LoadLiteLLM(path)
	if err != nil {
		return err
	}
	for _, name := range builtin.Models() {
		vendor, model, _ := strings.Cut(name, "/")
		ours, _ := builtin.Lookup(cost.Vendor(vendor), model)
		theirs, ok := litellm.Lookup(cost.Vendor(vendor), model)
		if !ok {
			fmt.Fprintf(stderr, "pricecheck: %s: not checked, the file has no usable entry\n", name)
			continue
		}
		for _, d := range diff(ours, theirs) {
			if _, err := fmt.Fprintf(stdout, "%s %s\n", name, d); err != nil {
				return err
			}
		}
	}
	return nil
}

// diff lists what theirs prices differently from ours, in a fixed order.
func diff(ours, theirs cost.Price) []string {
	out := diffTiers("", ours.Tiers, theirs.Tiers)
	// No threshold is a price too: the same one at every length.
	if ours.LongAbove != theirs.LongAbove {
		out = append(out, fmt.Sprintf("long context above: built-in %s, LiteLLM %s", threshold(ours.LongAbove), threshold(theirs.LongAbove)))
	}
	out = append(out, diffTiers("long context ", ours.LongTiers, theirs.LongTiers)...)
	if theirs.Residency != 0 && !same(ours.Residency, theirs.Residency) {
		built := "none"
		if ours.Residency != 0 {
			built = fmt.Sprintf("%.10gx", ours.Residency)
		}
		out = append(out, fmt.Sprintf("data residency: built-in %s, LiteLLM %.10gx", built, theirs.Residency))
	}
	return out
}

func diffTiers(prefix string, ours, theirs map[cost.Tier]cost.Rates) []string {
	var out []string
	for _, tier := range slices.Sorted(maps.Keys(theirs)) {
		for _, class := range slices.Sorted(maps.Keys(theirs[tier])) {
			rate := theirs[tier][class]
			built, ok := ours[tier][class]
			if ok && same(built, rate) {
				continue
			}
			text := "none"
			if ok {
				text = fmt.Sprintf("$%.10g", built)
			}
			out = append(out, fmt.Sprintf("%s%s %s: built-in %s, LiteLLM $%.10g", prefix, tier, class, text, rate))
		}
	}
	return out
}

// same says two rates are equal but for the rounding of LiteLLM's USD per
// token into USD per million.
func same(a, b float64) bool {
	return math.Abs(a-b) <= 1e-9*max(math.Abs(a), math.Abs(b))
}

func threshold(tokens int64) string {
	if tokens == 0 {
		return "none"
	}
	return fmt.Sprintf("%d tokens", tokens)
}
