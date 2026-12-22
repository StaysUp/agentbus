package main

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
	engine "github.com/staysup/agentbus/run"
)

// A harness's endpoint variable (Info.OwnEndpointEnv) set where the service
// runs, as the Claude desktop app and Cursor set ANTHROPIC_BASE_URL, refuses
// no turn and never reaches one (#208): every access that launches without it
// launches with it, the launch names the gateway, and the child's
// environment does not hold the service's value.
func TestWireIgnoresServiceEndpointEnv(t *testing.T) {
	t.Parallel()
	const base = "http://127.0.0.1:8787/s/s1/t/t1"
	const foreign = "https://gateway.example"
	for _, h := range harness.All() {
		info := h.Info()
		if info.NoModel {
			continue // no model, so no endpoint
		}
		v := info.OwnEndpointEnv
		if v == "" {
			t.Fatalf("%s: a harness that calls a model names no endpoint variable", info.Name)
		}
		plain := []string{"PATH=/usr/bin", "OPENROUTER_API_KEY=k"}
		wireIn := func(parent []string) engine.Wire {
			getenv := func(k string) string {
				for _, kv := range parent {
					if name, val, _ := strings.Cut(kv, "="); name == k {
						return val
					}
				}
				return ""
			}
			return runWire(getenv, func() []string { return parent },
				func(name string) (string, error) { return "/usr/bin/" + name, nil }, nil)
		}
		without, with := wireIn(plain), wireIn(append([]string{v + "=" + foreign}, plain...))
		launched := 0
		for _, a := range info.Access {
			if a.Disabled {
				continue
			}
			for _, ph := range []string{"", "placeholder"} {
				acc := engine.Access{Kind: a.Kind, Placeholder: ph, Model: "m"}
				if a.Kind == harness.OpenRouter {
					acc.KeyEnv = "OPENROUTER_API_KEY"
				}
				what := info.Name + " " + a.Kind + " placeholder=" + ph
				_, err0 := without(info.Name, base, acc)
				l, err := with(info.Name, base, acc)
				if err0 != nil {
					continue // this access needs what the test gives not (a login, a key)
				}
				if err != nil {
					t.Errorf("%s: refused with %s set: %v", what, v, err)
					continue
				}
				launched++
				env := childEnv(l.Env, l.SetEnv)
				for _, kv := range env {
					if kv == v+"="+foreign {
						t.Errorf("%s: the child got the service's %s", what, kv)
					}
				}
				if !strings.Contains(strings.Join(env, "\n")+"\n"+strings.Join(l.Args, "\n"), base) {
					t.Errorf("%s: the launch does not name the gateway: env %v args %v", what, l.Env, l.Args)
				}
			}
		}
		if launched == 0 {
			t.Errorf("%s: no access launched", info.Name)
		}
	}
}

func TestWithoutEnv(t *testing.T) {
	t.Parallel()
	got := withoutEnv([]string{"A=1", "ANTHROPIC_BASE_URL=x", "ANTHROPIC_BASE_URL_2=y", "B=2"}, "ANTHROPIC_BASE_URL")
	if strings.Join(got, " ") != "A=1 ANTHROPIC_BASE_URL_2=y B=2" {
		t.Fatalf("%v", got)
	}
	if got := withoutEnv([]string{"A=1", "B=2", "C=3"}, "A", "C"); strings.Join(got, " ") != "B=2" {
		t.Fatalf("%v", got)
	}
}
