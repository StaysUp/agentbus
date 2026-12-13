package gateway

// Plan usage: how much of the person's subscription plan is used, as the
// vendor says in a few headers of every model reply, or in the body of one
// service call. It is the one place a header's value reaches an event besides
// the User-Agent's first token, and only from the header names and the call
// the registry entry of the call's harness lists (harness.Plan), on a call
// whose plan is known: one on the tool's own login of a runner's turn
// (Credential.Own). Since 0.6.11 control holds no personal login, so no
// relayed call is on a plan. Each value is parsed into a number, a time
// or one short word; anything else is left out. The names, and the vendors
// they were seen on, are in each entry (harness/claude.go, codex.go, agy.go).

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
)

// planWord is the shape a status word must have to be kept.
var planWord = regexp.MustCompile(`^[a-z_]{1,32}$`)

// errQuotaTooLarge fails a quota call whose reply is past the size bound:
// the bounded decoder never runs on a body read whole first.
var errQuotaTooLarge = errors.New("gateway: the quota reply is too large")

// planReadings reads si's plan usage from a reply's headers: one reading
// per window of si's harness's entry whose used value is a number. Only the
// names that entry lists are read; nothing else of h.
func planReadings(h http.Header, si Signin) []event.Plan {
	plan := harness.PlanOf(si.Subscription)
	if plan == nil {
		return nil
	}
	var out []event.Plan
	for _, w := range plan.Windows {
		used, ok := planNumber(h.Get(w.Used))
		if !ok || used < 0 {
			continue
		}
		p := si.plan()
		p.Window, p.WindowMinutes, p.UsedPercent = w.Name, w.Minutes, math.Round(used*w.Scale*100)/100
		if w.MinutesHeader != "" {
			if m, err := strconv.Atoi(h.Get(w.MinutesHeader)); err == nil && m > 0 && m <= 366*24*60 {
				p.WindowMinutes = m
			}
		}
		if s, err := strconv.ParseInt(h.Get(w.Reset), 10, 64); err == nil && s > 0 && s < 1<<35 {
			t := time.Unix(s, 0).UTC()
			p.ResetsAt = &t
		}
		if w.Status != "" {
			if s := h.Get(w.Status); planWord.MatchString(s) {
				p.Status = s
			}
		}
		out = append(out, p)
	}
	return out
}

// plan is a reading of si's plan with no window yet.
func (si Signin) plan() event.Plan {
	return event.Plan{Subscription: si.Subscription, Account: si.Account}
}

// quotaOf is the quota call of ex's harness's entry when ex is that call, or
// nil.
func quotaOf(ex *exchange) *harness.PlanQuota {
	if ex.signin.Subscription == "" {
		return nil
	}
	plan := harness.PlanOf(ex.signin.Subscription)
	if plan == nil || plan.Quota == nil || plan.Quota.Path != ex.call.Path {
		return nil
	}
	return plan.Quota
}

// planNumber parses a header's number, finite only.
func planNumber(s string) (float64, bool) {
	if s == "" || len(s) > 32 {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// planRefresh is how long a reading that has not changed goes unstored:
// past it, the next reply that carries it stores it again, so the record
// says how recent it is. A runner's probe keeps the same rule.
const planRefresh = harness.PlanRefresh

// planSeen is the last reading stored, per subscription, connect, account
// and window: a new connect's first reading is stored even when it is the
// same.
type planSeen struct {
	mu   sync.Mutex
	last map[[3]string]planStored
}

type planStored struct {
	plan event.Plan
	at   time.Time
}

// changed says p should be stored at now: it differs from the last stored
// for its subscription, account and window, or that one is planRefresh old.
// It records p as stored when so.
func (s *planSeen) changed(p event.Plan, now time.Time) bool {
	k := [3]string{p.Subscription, p.Account, p.Window}
	s.mu.Lock()
	defer s.mu.Unlock()
	if was, ok := s.last[k]; ok && samePlan(was.plan, p) && now.Sub(was.at) < planRefresh {
		return false
	}
	if s.last == nil {
		s.last = map[[3]string]planStored{}
	}
	s.last[k] = planStored{plan: p, at: now}
	return true
}

func samePlan(a, b event.Plan) bool {
	if (a.ResetsAt == nil) != (b.ResetsAt == nil) || (a.ResetsAt != nil && !a.ResetsAt.Equal(*b.ResetsAt)) {
		return false
	}
	return a.UsedPercent == b.UsedPercent && a.WindowMinutes == b.WindowMinutes && a.Status == b.Status
}

// recordPlans emits plan.usage events for each changed reading. A reading
// goes with its call's record: one of a call on the tool's own login names
// the call's session and turn, since the runner records that call and sends
// it to control with the turn (runner/record.go); one control's relay
// credentialed names none, the plan being the sign-in's, not a session's.
func (g *Gateway) recordPlans(ex *exchange, plans []event.Plan) {
	now := g.now()
	for _, p := range plans {
		if !g.plans.changed(p, now) {
			continue
		}
		e := event.Event{
			ID:       "e-" + g.run + "-" + strconv.FormatUint(g.seq.Add(1), 10),
			Kind:     event.PlanUsage,
			Time:     now,
			Exchange: ex.id,
			Vendor:   g.adapter.Vendor(),
			Plan:     &p,
		}
		if ex.own {
			e.Session, e.Turn = ex.session, ex.runTurn
		}
		g.queue.push(e)
	}
}

// readPlan stores the plan usage a reply to ex carries, when ex's plan is
// known (Signin). The event names the call it came from.
func (g *Gateway) readPlan(ex *exchange, h http.Header) {
	if ex.signin.Subscription == "" {
		return
	}
	g.recordPlans(ex, planReadings(h, ex.signin))
}

// readQuota reads and parses the JSON body of the quota call q of ex's
// harness's entry, mapping it to plan.usage. It restores resp.Body so the
// caller receives the original reply intact. If reading the upstream
// response body fails, the error is returned so the proxy fails rather than
// hiding a broken stream. A body that decodes but does not parse records
// nothing and never fails the call.
func (g *Gateway) readQuota(ex *exchange, q *harness.PlanQuota, resp *http.Response) error {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDecoded+1))
	_ = resp.Body.Close()
	if err != nil {
		return err
	}
	if len(body) > maxDecoded {
		return errQuotaTooLarge
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	plain, err := decode(resp.Header.Get("Content-Encoding"), body, "reply", false)
	if err != nil {
		return nil
	}
	switch q.Format {
	case harness.QuotaBuckets:
		g.recordPlans(ex, parseQuotaBuckets(plain, ex.signin))
	}
	return nil
}

type quotaSummary struct {
	Groups []struct {
		Buckets []struct {
			BucketID          string   `json:"bucketId"`
			RemainingFraction *float64 `json:"remainingFraction"`
			ResetTime         string   `json:"resetTime"`
		} `json:"buckets"`
	} `json:"groups"`
}

// parseQuotaBuckets maps a retrieveUserQuotaSummary body to event.Plan
// readings of si's plan: Window = bucketId, UsedPercent = round((1 -
// remainingFraction) * 100), ResetsAt = resetTime, WindowMinutes 300 for 5h
// buckets and 10080 for weekly ones (0 for unknown bucket ids).
func parseQuotaBuckets(body []byte, si Signin) []event.Plan {
	var summary quotaSummary
	if err := json.Unmarshal(body, &summary); err != nil {
		return nil
	}
	var out []event.Plan
	for _, group := range summary.Groups {
		for _, b := range group.Buckets {
			if b.BucketID == "" || b.RemainingFraction == nil {
				continue
			}
			rem := *b.RemainingFraction
			if rem < 0 {
				rem = 0
			} else if rem > 1 {
				rem = 1
			}
			p := si.plan()
			p.Window, p.WindowMinutes, p.UsedPercent = b.BucketID, bucketMinutes(b.BucketID), math.Round((1.0-rem)*100)
			if b.ResetTime != "" {
				if t, err := time.Parse(time.RFC3339Nano, b.ResetTime); err == nil {
					u := t.UTC()
					p.ResetsAt = &u
				} else if t, err := time.Parse(time.RFC3339, b.ResetTime); err == nil {
					u := t.UTC()
					p.ResetsAt = &u
				}
			}
			out = append(out, p)
		}
	}
	return out
}

func bucketMinutes(id string) int {
	switch {
	case strings.HasSuffix(id, "-5h") || id == "5h":
		return 300
	case strings.HasSuffix(id, "-weekly") || id == "weekly":
		return 10080
	default:
		return 0
	}
}
