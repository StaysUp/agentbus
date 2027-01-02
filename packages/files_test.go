package packages

import (
	"maps"
	"strings"
	"testing"

	"github.com/staysup/agentbus/homefiles"
)

const filesPackage = `package: builder_files
kind: agent
version: 1
title: Builder with files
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
  files:
    CLAUDE.md: |
      Run the tests before you finish.
    memory/MEMORY.md: "- notes go here"
`

// An agent package may carry files: the agent made from it gets them as
// they are.
func TestAgentPackageFiles(t *testing.T) {
	p, err := Parse([]byte(filesPackage))
	if err != nil {
		t.Fatal(err)
	}
	f, r := FillAgent(p, nil)
	if r != nil {
		t.Fatal(r)
	}
	want := map[string]string{"CLAUDE.md": "Run the tests before you finish.\n", "memory/MEMORY.md": "- notes go here"}
	if !maps.Equal(f.Texts, want) || len(f.Fields.Files) != 2 {
		t.Errorf("texts %q, files %v", f.Texts, f.Fields.Files)
	}
	for p, text := range want {
		if f.Fields.Files[p] != homefiles.FileOf([]byte(text)) {
			t.Errorf("%s: %v", p, f.Fields.Files[p])
		}
	}
	if f.Fields.Model != "sonnet" {
		t.Errorf("model %q", f.Fields.Model)
	}
}

func TestAgentPackageFilesRefused(t *testing.T) {
	for name, files := range map[string]string{
		"an input":       "    CLAUDE.md: $inputs.model\n",
		"a login's path": "    .credentials.json: x\n",
		"not .md":        "    settings.json: x\n",
		"above the home": "    ../CLAUDE.md: x\n",
		"not text":       "    CLAUDE.md:\n      a: b\n",
		"not a map":      "",
	} {
		pkg := strings.Replace(filesPackage, "    CLAUDE.md: |\n      Run the tests before you finish.\n    memory/MEMORY.md: \"- notes go here\"\n", files, 1)
		if name == "not a map" {
			pkg = strings.Replace(filesPackage, "  files:\n    CLAUDE.md: |\n      Run the tests before you finish.\n    memory/MEMORY.md: \"- notes go here\"\n", "  files: notes\n", 1)
		}
		if pkg == filesPackage {
			t.Fatalf("%s: the package did not change", name)
		}
		if _, err := Parse([]byte(pkg)); err == nil || !strings.Contains(err.Error(), "spec.files") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A package of before 0.8.3 named them memory: it is told the new name.
func TestAgentPackageMemoryIsFiles(t *testing.T) {
	_, err := Parse([]byte(strings.Replace(filesPackage, "  files:\n", "  memory:\n", 1)))
	if err == nil || !strings.Contains(err.Error(), "spec.memory: is called files now") {
		t.Errorf("%v", err)
	}
}
