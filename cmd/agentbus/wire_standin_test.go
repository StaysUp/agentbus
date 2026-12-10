package main

import (
	"strings"

	engine "github.com/staysup/agentbus/run"
)

// The fake agents' controls are explicit test settings. Ordinary runner
// variables still go through the production filter. This also keeps the
// launch golden's reporting directory available to its fake agent.
func init() {
	runWire = func(getenv func(string) string, environ func() []string, lookPath func(string) (string, error), probed func(string) string) engine.Wire {
		wire := wireAgent(getenv, environ, lookPath, probed)
		return func(agent, base string, access engine.Access) (engine.Launch, error) {
			launch, err := wire(agent, base, access)
			if err != nil {
				return launch, err
			}
			for _, kv := range launch.Env {
				name, _, _ := strings.Cut(kv, "=")
				if strings.HasPrefix(name, "ABTEST_FAKE_") || name == "ABTEST_LAUNCH_DIR" {
					launch.SetEnv = append(launch.SetEnv, kv)
				}
			}
			return launch, nil
		}
	}
}
