package queue

import "github.com/staysup/agentbus/harness"

// The sources of a turn's model (ModelSourceOf), as turn.started's
// model_source names them.
const (
	ModelFromRequest = "request" // the turn named its model
	ModelFromAgent   = "agent"   // the saved agent's model
	ModelFromSession = "session" // a retry keeps the model of the turn it continues
	ModelFromHarness = "harness" // none named: the harness's default
)

// ModelSourceOf is why turn job j runs the model it does (his ruling,
// 2026-12-10, 0.6.16 recording: "the reason a model was chosen, on the
// turn"), read from the job alone: a retry that keeps a model kept it from
// the turn it continues; any other turn with a model named it; one with
// none takes its agent's, or else the harness's default. "" for a job that
// is no turn, and for a command line, which runs no model.
func ModelSourceOf(j Job) string {
	h, known := harness.Get(j.Spec.Harness)
	switch {
	case j.Kind != KindTurn, known && h.Info().NoModel:
		return ""
	case j.Spec.Model != "" && j.Links.Retry != nil:
		return ModelFromSession
	case j.Spec.Model != "":
		return ModelFromRequest
	case j.Spec.AgentModel != "":
		return ModelFromAgent
	}
	return ModelFromHarness
}
