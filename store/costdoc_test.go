package store

import (
	"reflect"
	"strings"
	"testing"
)

// Null cost_usd means nothing has a known cost above $0, not that no call has
// one: an incomplete sum of calls that each cost $0 is null too (#94 review).
func TestCostNullDocSaysAboveZero(t *testing.T) {
	for _, v := range []any{Turn{}, Session{}} {
		f, _ := reflect.TypeOf(v).FieldByName("CostUSD")
		if d := f.Tag.Get("doc"); !strings.Contains(d, "known cost above $0") || strings.Contains(d, "none of its calls") {
			t.Errorf("%T.cost_usd: %s", v, d)
		}
	}
}
