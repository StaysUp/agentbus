package queue

import (
	"reflect"
	"strings"
	"testing"
)

// A runner's result leaves cost_usd out when the turn's cost is unknown, and
// its doc says so (#94 review).
func TestResultCostDocSaysAbsentIsUnknown(t *testing.T) {
	f, _ := reflect.TypeOf(Result{}).FieldByName("CostUSD")
	if d := f.Tag.Get("doc"); !strings.Contains(d, "Absent when it is unknown") {
		t.Errorf("Result.cost_usd: %s", d)
	}
}
