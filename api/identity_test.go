package api

import (
	"slices"
	"testing"
)

func TestOpenAPIEventIdentityIsOptional(t *testing.T) {
	t.Parallel()
	doc := loadSpec(t)
	fields := doc.Components.Schemas["EventFields"].Value
	for _, name := range []string{"from", "to", "for"} {
		field := fields.Properties[name]
		if field == nil || field.Value.Description == "" || slices.Contains(fields.Required, name) {
			t.Errorf("identity field %s must be documented and optional: %+v", name, field)
		}
	}
	for _, name := range []string{"owner", "agent_id", "origin"} {
		if fields.Properties[name] == nil {
			t.Errorf("existing field %s is missing", name)
		}
	}
}
