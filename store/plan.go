package store

import (
	"encoding/json"
	"fmt"

	"github.com/staysup/agentbus/event"
)

// PlanUsage is the latest plan.usage stored per vendor, subscription,
// connect, whose plan it is and window, in the record's order. Whose plan is
// the account key when the reading has one, so one account on two machines
// is one reading (the latest), else the runner that read it (PLAN_0_6_11
// section 10). The gateway stores a
// reading only when it changes or goes stale (gateway/plan.go), so these
// are few.
//
// It reads one row of plan_latest per reading listed, and that reading's
// event by its seq, never every plan.usage stored (2026-12-10 audit: 4,909
// rows and 1.9 MB read to list 8, 0.65 to 0.96 s when cold).
func (s *Store) PlanUsage() ([]event.Event, error) {
	rows, err := s.r.Query(planUsageSQL)
	if err != nil {
		return nil, fmt.Errorf("store: read plan usage: %w", err)
	}
	defer rows.Close()
	var out []event.Event
	for rows.Next() {
		var data string
		var seq int64
		if err := rows.Scan(&data, &seq); err != nil {
			return nil, fmt.Errorf("store: read plan usage: %w", err)
		}
		var e event.Event
		if json.Unmarshal([]byte(data), &e) != nil || e.Plan == nil {
			continue
		}
		e.Seq = seq
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read plan usage: %w", err)
	}
	return out, nil
}

// planUsageSQL lists the latest reading of each group, in the record's order
// (TestPlanUsageReadsOnlyTheLatest).
const planUsageSQL = `SELECT e.data, e.seq FROM plan_latest p JOIN events e ON e.seq = p.seq ORDER BY p.seq`

// planGroup is the group a plan.usage event's data falls in, as one value:
// its vendor, subscription, connect, whose plan it is (the account key, else
// the runner) and window. json_array keeps each part's type, and a missing
// part apart from an empty one, as GROUP BY over the five parts did.
func planGroup(data string) string {
	return `json_array(json_extract(` + data + `, '$.vendor'), json_extract(` + data + `, '$.plan.subscription'),
		json_extract(` + data + `, '$.plan.connection'),
		COALESCE(NULLIF(json_extract(` + data + `, '$.plan.account'), ''), 'runner:' || COALESCE(json_extract(` + data + `, '$.plan.runner'), '')),
		json_extract(` + data + `, '$.plan.window'))`
}

// planSchema keeps, per group, the seq of its latest plan.usage: a helper of
// the record, never a second source. The trigger writes it in the same step
// as each plan.usage event, whoever appends it, and planFill makes it once
// from the record for a store from before it (or one it was lost from: drop
// the table and the meta row, and the next open makes it again). The record
// is append-only, so a group's latest only ever moves to a higher seq.
var planSchema = `
CREATE TABLE IF NOT EXISTS plan_latest (
	grp TEXT PRIMARY KEY,
	seq INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS plan_latest_on_insert AFTER INSERT ON events
WHEN NEW.kind = 'plan.usage'
BEGIN
	INSERT INTO plan_latest(grp, seq) VALUES(` + planGroup("NEW.data") + `, NEW.seq)
		ON CONFLICT(grp) DO UPDATE SET seq = MAX(seq, excluded.seq);
END;
`

// planFill makes plan_latest from every plan.usage of the record, once: the
// meta row says it was made, and the trigger has kept it since.
var planFill = `INSERT INTO plan_latest(grp, seq)
	SELECT ` + planGroup("data") + ` AS g, MAX(seq) FROM events
	WHERE kind = 'plan.usage' AND NOT EXISTS (SELECT 1 FROM meta WHERE key = 'plan_latest')
	GROUP BY g
	ON CONFLICT(grp) DO UPDATE SET seq = MAX(seq, excluded.seq);
INSERT INTO meta(key, value) VALUES('plan_latest', '1') ON CONFLICT DO NOTHING;`
