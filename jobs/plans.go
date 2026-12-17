package jobs

// Plan usage a runner's probe read from a tool's own status command
// (harness.Info.ReadStatus), on its report's rows (harness.Report.Plan).
// Control records each reading as a plan.usage of the runner, so GET
// /api/v0/plan-usage reads it from the record as it reads one the runner's
// gateway took from a model call.

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/queue"
)

// recordPlans records each plan reading of c, a report control took from
// runner rn, once per reading the runner stamped (harness.PlanReading's
// ReadAt): its id is made from the runner, the harness, the window and that
// time, so the same report sent again, or every queue.ReportEvery
// intervals, adds nothing. A reading that cannot be stored is logged and
// left: the next stamp records it.
func (s *Server) recordPlans(rn queue.Runner, c *queue.Capabilities) {
	if s.cfg.Record == nil || c == nil {
		return
	}
	for _, row := range c.CLIs {
		plan := harness.PlanOf(row.Name)
		if plan == nil || len(row.Plan) == 0 {
			continue
		}
		for _, p := range row.Plan {
			e := event.Event{ID: planEventID(rn.ID, row.Name, p), Kind: event.PlanUsage, Time: p.ReadAt.UTC(), Vendor: plan.Vendor,
				Plan: &event.Plan{Subscription: row.Name, Account: row.Account, Runner: machineOf(rn, c), Window: p.Window,
					WindowMinutes: p.WindowMinutes, UsedPercent: p.UsedPercent, ResetsAt: utc(p.ResetsAt)}}
			if _, err := s.cfg.Record.AppendOnce(e); err != nil && s.Logf != nil {
				s.Logf("jobs.plan_record_failed runner=%s harness=%s", rn.ID, row.Name)
			}
		}
	}
}

// planEventID is the id of the plan.usage of reading p of harness h on
// runner: the same reading stamped once gets one id.
func planEventID(runner, h string, p harness.PlanReading) string {
	sum := sha256.Sum256([]byte(runner + "\x00" + h + "\x00" + p.Window + "\x00" + p.ReadAt.UTC().Format(time.RFC3339Nano)))
	return "evt_plan_" + hex.EncodeToString(sum[:12])
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// machineOf is the machine a plan reading of runner rn is named by: the one
// its sign-in holds, which a report never changes (queue/machines.go), and
// which the heartbeat claims (queue.NameMachine) before it records a
// reading. The report's is a fallback for a report that names none.
func machineOf(rn queue.Runner, c *queue.Capabilities) string {
	if m := rn.MachineID(); m != "" {
		return m
	}
	return c.MachineID()
}
