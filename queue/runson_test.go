package queue

import (
	"reflect"
	"strings"
	"testing"
)

// RunsOn carries every field of the saved agent, by the names Spec gives them, so a
// new one is held as soon as it is declared, and no field of the turn from is.
func TestRunsOnCarriesTheWholeAgent(t *testing.T) {
	var from, got Spec
	v := reflect.ValueOf(&from).Elem()
	for i := range v.NumField() {
		if f := v.Field(i); f.Kind() == reflect.String {
			f.SetString(v.Type().Field(i).Name)
		}
	}
	got.RunsOn(from)
	g := reflect.ValueOf(got)
	for i := range g.NumField() {
		f := g.Type().Field(i)
		if f.Type.Kind() != reflect.String {
			continue
		}
		// Two are no field of the agent: AgentKey is the key the turn's own request
		// named, and AgentBox is the queue's own word (unboxed).
		agents := f.Name != "AgentKey" && f.Name != "AgentBox" && (strings.HasPrefix(f.Name, "Agent") || f.Name == "Harness" || f.Name == "Access" || f.Name == "KeyEnv")
		if carried := !g.Field(i).IsZero(); carried != agents {
			t.Errorf("%s: carried %v, want %v", f.Name, carried, agents)
		}
	}
}
