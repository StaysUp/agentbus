package packages

import (
	"strings"
	"testing"
)

const memoryPackage = `package: builder_mem
kind: agent
version: 1
title: Builder with memory
description: A builder that starts with its own rules.
inputs:
  type: object
  properties:
    model:
      type: string
      default: sonnet
spec:
  name: Builder
  harness: claude
  access: subscription
  mode: direct
  model: $inputs.model
  memory:
    CLAUDE.md: |
      Run the tests before you finish.
    memory/MEMORY.md: "- notes go here"
`

// An agent package may carry memory files: the agent made from it gets
// them as they are.
func TestAgentPackageMemory(t *testing.T) {
	p, err := Parse([]byte(memoryPackage))
	if err != nil {
		t.Fatal(err)
	}
	f, r := FillAgent(p, nil)
	if r != nil {
		t.Fatal(r)
	}
	if f.Fields.Memory["CLAUDE.md"] != "Run the tests before you finish.\n" || f.Fields.Memory["memory/MEMORY.md"] != "- notes go here" || len(f.Fields.Memory) != 2 {
		t.Errorf("memory %q", f.Fields.Memory)
	}
	if f.Fields.Model != "sonnet" {
		t.Errorf("model %q", f.Fields.Model)
	}
}

func TestAgentPackageMemoryRefused(t *testing.T) {
	for name, memory := range map[string]string{
		"an input":       "    CLAUDE.md: $inputs.model\n",
		"a login's path": "    .credentials.json: x\n",
		"not .md":        "    settings.json: x\n",
		"above the home": "    ../CLAUDE.md: x\n",
		"not text":       "    CLAUDE.md:\n      a: b\n",
		"not a map":      "",
	} {
		pkg := strings.Replace(memoryPackage, "    CLAUDE.md: |\n      Run the tests before you finish.\n    memory/MEMORY.md: \"- notes go here\"\n", memory, 1)
		if name == "not a map" {
			pkg = strings.Replace(memoryPackage, "  memory:\n    CLAUDE.md: |\n      Run the tests before you finish.\n    memory/MEMORY.md: \"- notes go here\"\n", "  memory: notes\n", 1)
		}
		if pkg == memoryPackage {
			t.Fatalf("%s: the package did not change", name)
		}
		if _, err := Parse([]byte(pkg)); err == nil || !strings.Contains(err.Error(), "spec.memory") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
