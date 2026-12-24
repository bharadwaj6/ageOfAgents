// Package state derives the Scheduler's state by replaying the Event Log. The
// replay is a pure function of the event stream (docs/design/adr/001-event-sourced-truth.md):
// there is no separate authoritative store to keep consistent.
package state

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// charge adds an attempt's spend to its ticket, the ticket's Goal and the whole
// log. Every event that records spend is charged through here (see ChargeOf) —
// a proposal, a losing Best-of-N proposal included, a decomposition, and
// equally an attempt that failed or was retried — so the spend governor sees
// the full burn, not just the work that succeeded.
func (s *State) charge(ticketID string, c Charge) {
	t := s.Tickets[ticketID]
	if t == nil {
		return
	}
	t.Add(c)
	s.Spend.Add(c)
	if g := s.Goals[t.GoalID]; g != nil {
		g.Add(c)
	}
}

func removeWorker(workers []string, worker string) []string {
	var out []string
	for _, w := range workers {
		if w != worker {
			out = append(out, w)
		}
	}
	return out
}

// TicketStatus is the lifecycle stage of a ticket.
type TicketStatus string

const (
	StatusPending    TicketStatus = "pending"    // created; dependencies not yet satisfied
	StatusReady      TicketStatus = "ready"      // dependencies satisfied; dispatchable
	StatusClaimed    TicketStatus = "claimed"    // a worker took ownership
	StatusRunning    TicketStatus = "running"    // worker is executing
	StatusProposed   TicketStatus = "proposed"   // proposal submitted; awaiting merge queue
	StatusAwaiting   TicketStatus = "awaiting"   // verified; parked for human approval (ADR 008)
	StatusMerged     TicketStatus = "merged"     // verified and merged (terminal, success)
	StatusFailed     TicketStatus = "failed"     // gave up (terminal, failure)
	StatusDecomposed TicketStatus = "decomposed" // split into children (terminal; work moved to children)
)

// IsTerminal reports whether the status is an end state.
func (s TicketStatus) IsTerminal() bool {
	return s == StatusMerged || s == StatusFailed || s == StatusDecomposed
}

// Goal is a submitted objective.
type Goal struct {
	ID             string
	Text           string
	Source         string    // entry point that submitted it ("human", "github-webhook", a front door's name)
	Ref            string    // origin reference: a URL or "tracker:id"; empty when none
	By             string    // who submitted it, as the submitter reported; empty when unknown
	SubmittedAt    time.Time // timestamp of the GoalSubmitted event that created it
	SubmittedSeq   int       // sequence number of that event, so a duplicate submit can name it
	Amendments     []string  // steering guidance appended mid-run (GoalAmended)
	Spend                    // what this Goal's tickets spent, failed and retried attempts included (spend governor)
	BudgetExceeded bool      // the per-Goal token/USD budget tripped; no more work is dispatched
	Cancelled      bool      // withdrawn (GoalCancelled); none of its work may land from here on
	CancelledSeq   int       // seq of the first GoalCancelled for it; 0 if never cancelled
	Branch         string    // Goal branch its tickets merge onto (PR delivery mode, ADR 016); empty in local mode
	Delivered      bool      // its branch was pushed and its pull request opened (Delivered), or is itself the delivery
	DeliveredLocal bool      // delivery ended at the local branch: nothing was pushed (ADR 023)
	PRURL          string    // the pull request Delivered reported; empty when delivery was push only
	DeliveryError  string    // why the latest delivery attempt failed; cleared once delivered
	// DeliveryFailedSeq is the seq of the DeliveryFailed behind DeliveryError, so a
	// run can tell its own stuck delivery from one an earlier run left behind; 0
	// when delivery has never failed, and cleared with DeliveryError once delivered.
	DeliveryFailedSeq int
}

// EffectiveText is the Goal's text plus any mid-run amendments, as handed to a
// worker for context. Amendments steer future dispatches without rewriting the
// original objective.
func (g *Goal) EffectiveText() string {
	if len(g.Amendments) == 0 {
		return g.Text
	}
	var b strings.Builder
	b.WriteString(g.Text)
	b.WriteString("\n\nAmendments (most recent guidance):")
	for _, a := range g.Amendments {
		b.WriteString("\n- ")
		b.WriteString(a)
	}
	return b.String()
}

// Ticket is a unit of work in the task graph.
type Ticket struct {
	ID             string
	GoalID         string
	Title          string
	DependsOn      []string
	Children       []string // set when the ticket is decomposed into child tickets
	IdempotencyKey string
	Status         TicketStatus
	Worker         string   // ID of the worker that currently or most recently held it
	ActiveWorkers  []string // IDs of all currently active workers for this ticket (Best-of-N)
	Attempts       int      // how many dispatches have been attempted
	Branch         string   // for StatusProposed: git branch with the candidate
	Commit         string
	Summary        string // one-line description of the merged/proposed change, shared with dependents
	Trace          string
	Depth          int      // decomposition depth; tickets seeded from a goal are 0
	Amendments     []string // steering guidance dynamically added to the ticket
	Approved       bool     // a human approved the parked proposal (ADR 008)
	Rejected       bool     // a human rejected the parked proposal (ADR 008)
	Unchecked      bool     // it merged with no Gate commands to run: nothing tested it
	DecidedSeq     int      // seq of the ApprovalGranted/ApprovalDenied that decided it; 0 if undecided
	FailedSeq      int      // seq of the event that put it in StatusFailed; 0 if it never failed
	LastActivity   time.Time
	LastFailReason string // reason of the most recent verification failure (crash-loop detection)
	LastFailOutput string // verifier output of the most recent failure, fed back into the retry prompt
	SameFailCount  int    // consecutive verification failures sharing LastFailReason
	Worktree       string // preserved checkout of a terminally-failed attempt (warm handoff); empty otherwise

	// Who works on it, and how that has gone (ADR 024).
	Agent         string            // Backend that made the latest attempt; empty on a log that does not say
	AgentFailures int               // attempts Agent has failed since it took the ticket over
	AgentErrored  bool              // the last of those broke down by itself, rather than being rejected
	Interrupted   api.InterruptKind // why the latest attempt stopped part way; empty when it did not
	Crashes       int               // times in a row that aoa died while an attempt at it was running
	AgentDeaths   int               // times in a row that Agent's process was killed while it worked on it
	Checkout      string            // worktree of the latest attempt, until it is removed or handed over
	AgentPID      int               // process of the latest attempt's harness; 0 when not recorded
	AgentStarted  string            // when that process started, as the system prints it
	Spend                           // what every attempt at this ticket spent
}

// State is the derived snapshot produced by folding events.
type State struct {
	Goals       map[string]*Goal
	Tickets     map[string]*Ticket
	TicketOrder []string          `json:"ticket_order"`  // creation order, for deterministic iteration
	KeyToTicket map[string]string `json:"key_to_ticket"` // idempotency key -> ticket ID (dedupe)
	KeyToGoal   map[string]string `json:"key_to_goal"`   // idempotency key -> goal ID (dedupe)
	LastSeq     int
	Spend       Spend // what every attempt on the log spent
	// BudgetsExhausted maps each budget window a BudgetExhausted closed (see
	// BudgetWindow: "run", or "day:2026-09-20") to the seq of the latest one.
	BudgetsExhausted map[string]int `json:"budgets_exhausted,omitempty"`
	// Agents holds what is known of each Backend that has been unusable, by name.
	Agents map[string]*AgentHold `json:"agents,omitempty"`
	// Sessions are agent sessions aoa observed but did not start (ADR 022),
	// keyed by session ID.
	Sessions map[string]*Session `json:"sessions,omitempty"`
}

// AgentHold is why and for how long a Backend is not to be used.
type AgentHold struct {
	Kind   api.InterruptKind
	Reason string    // what the agent said
	Until  time.Time // when it is tried again; zero for one that is signed out
	Seq    int       // seq of the WorkInterrupted that set it
	Count  int       // holds in a row, without a finished attempt in between
}

// AgentHeld returns the hold the named Backend is under at now, or nil when it
// can be used. since is where the current run began on the log: an agent that was
// signed out before it is worth asking again.
func (s *State) AgentHeld(name string, since int, now time.Time) *AgentHold {
	h := s.Agents[name]
	switch {
	case h == nil:
		return nil
	case h.Kind == api.InterruptSignedOut:
		if h.Seq <= since {
			return nil
		}
	case !now.Before(h.Until):
		return nil
	}
	return h
}

// endAttempt records that the worktree of the latest attempt is no longer its:
// it was removed, or handed over to a person.
func (t *Ticket) endAttempt() {
	t.Checkout, t.Interrupted = "", ""
	t.AgentPID, t.AgentStarted = 0, ""
}

// New returns an empty State.
func New() *State {
	return &State{
		Goals:       map[string]*Goal{},
		Tickets:     map[string]*Ticket{},
		KeyToTicket: map[string]string{},
		KeyToGoal:   map[string]string{},
		Sessions:    map[string]*Session{},
	}
}

// Fold builds State from a slice of events in order.
func Fold(events []api.Event) (*State, error) {
	s := New()
	for _, e := range events {
		if err := s.Apply(e); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Apply folds a single event into the state.
func (s *State) Apply(e api.Event) error {
	switch e.Type {
	case api.StateSnapshot:
		var p api.StateSnapshotPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if err := json.Unmarshal(p.State, s); err != nil {
			return fmt.Errorf("decode state snapshot: %w", err)
		}
	case api.GoalSubmitted:
		var p api.GoalSubmittedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		// Idempotency: a Goal submitted from an at-least-once source (a redelivered
		// webhook, a re-run trigger) must not become a second Goal, and must not
		// reset the spend of the one already on the log (ADR 010).
		if p.IdempotencyKey != "" {
			if _, seen := s.KeyToGoal[p.IdempotencyKey]; seen {
				break
			}
			s.KeyToGoal[p.IdempotencyKey] = p.GoalID
		}
		if _, exists := s.Goals[p.GoalID]; exists {
			break
		}
		s.Goals[p.GoalID] = &Goal{
			ID: p.GoalID, Text: p.Text,
			Source: p.Source, Ref: p.Ref, By: p.By,
			SubmittedAt: e.Timestamp, SubmittedSeq: e.Seq,
		}

	case api.TicketCreated:
		var p api.TicketCreatedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		// Idempotency: a duplicate logical ticket is a no-op (ADR 001).
		if p.IdempotencyKey != "" {
			if _, seen := s.KeyToTicket[p.IdempotencyKey]; seen {
				break
			}
			s.KeyToTicket[p.IdempotencyKey] = p.TicketID
		}
		if _, exists := s.Tickets[p.TicketID]; exists {
			break
		}
		s.Tickets[p.TicketID] = &Ticket{
			ID:             p.TicketID,
			GoalID:         p.GoalID,
			Title:          p.Title,
			DependsOn:      p.DependsOn,
			IdempotencyKey: p.IdempotencyKey,
			Depth:          p.Depth,
			Status:         StatusPending,
			LastActivity:   e.Timestamp,
		}
		s.TicketOrder = append(s.TicketOrder, p.TicketID)

	case api.TicketDecomposed:
		var p api.TicketDecomposedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		// The parent's work has moved to its children; mark it terminal.
		if t := s.Tickets[p.TicketID]; t != nil {
			t.Status = StatusDecomposed
			t.ActiveWorkers = nil
			t.Children = p.Children
			t.LastActivity = e.Timestamp
		}

	case api.TicketReady:
		var p api.TicketReadyPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil && t.Status == StatusPending {
			t.Status = StatusReady
		}

	case api.TicketClaimed:
		var p api.TicketClaimedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil {
			t.Status = StatusClaimed
			t.Worker = p.Worker
			t.ActiveWorkers = append(t.ActiveWorkers, p.Worker)
			t.Attempts++
			t.LastActivity = e.Timestamp
		}

	case api.WorkStarted:
		var p api.WorkStartedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil {
			t.Status = StatusRunning
			t.LastActivity = e.Timestamp
			if p.Agent != t.Agent {
				t.Agent, t.AgentFailures, t.AgentErrored, t.AgentDeaths = p.Agent, 0, false, 0
			}
			t.endAttempt()
			t.Checkout = p.Worktree
		}

	case api.Heartbeat:
		var p api.HeartbeatPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil {
			t.LastActivity = e.Timestamp
			if p.PID != 0 {
				t.AgentPID, t.AgentStarted = p.PID, p.Started
			}
		}

	case api.ProposalSubmitted:
		var p api.ProposalSubmittedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil {
			t.ActiveWorkers = removeWorker(t.ActiveWorkers, p.Worker)
			if t.Status == StatusPending || t.Status == StatusReady || t.Status == StatusClaimed || t.Status == StatusRunning {
				t.Status = StatusProposed
				t.Worker = p.Worker // lock the ticket to the worker who proposed it
				t.Branch = p.Branch
				t.Commit = p.Commit
				t.Summary = p.Summary
				t.Trace = p.Trace
			}
			t.Crashes, t.AgentDeaths = 0, 0
			// It works. A limit or an outage still runs its time: another worker may
			// have met it since this one last asked for anything.
			if h := s.Agents[t.Agent]; h != nil {
				h.Count = 0
				if h.Kind == api.InterruptSignedOut {
					delete(s.Agents, t.Agent)
				}
			}
			t.LastActivity = e.Timestamp
		}

	case api.VerificationPassed:
		// No status change here; the merge step (Merged) is the transition.
		var p api.VerificationPassedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil {
			t.Unchecked = p.Unchecked
		}

	case api.VerificationFailed:
		var p api.VerificationFailedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		// Send the ticket back to Ready for another attempt; the reconciler
		// caps attempts and emits TicketFailed when exhausted.
		if t := s.Tickets[p.TicketID]; t != nil {
			t.ActiveWorkers = removeWorker(t.ActiveWorkers, p.Worker)
			if t.Status == StatusProposed && t.Worker == p.Worker {
				if len(t.ActiveWorkers) > 0 {
					t.Status = StatusRunning
				} else {
					t.Status = StatusReady
				}
			} else if t.Status == StatusPending || t.Status == StatusReady || t.Status == StatusClaimed || t.Status == StatusRunning {
				if len(t.ActiveWorkers) == 0 {
					t.Status = StatusReady
				} else {
					t.Status = StatusRunning
				}
			}
			// Track the consecutive identical-reason failure streak so the
			// reconciler can detect a crash loop (same failure, no progress).
			if p.Reason != "" && p.Reason == t.LastFailReason {
				t.SameFailCount++
			} else {
				t.LastFailReason = p.Reason
				t.SameFailCount = 1
			}
			t.LastFailOutput = p.Output
			t.AgentFailures++
			t.AgentErrored = false
			t.endAttempt()
			t.Worker = ""
			t.Branch, t.Commit, t.Summary, t.Trace = "", "", "", ""
			t.LastActivity = e.Timestamp
		}

	case api.Merged:
		var p api.MergedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil {
			t.Status = StatusMerged
			t.ActiveWorkers = nil
			t.endAttempt()
			t.Commit = p.Commit
			t.LastActivity = e.Timestamp
			// In PR delivery mode the merge landed on the Goal's own branch.
			if g := s.Goals[t.GoalID]; g != nil && p.Branch != "" {
				g.Branch = p.Branch
			}
		}

	case api.TicketFailed:
		var p api.TicketFailedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil {
			t.ActiveWorkers = removeWorker(t.ActiveWorkers, p.Worker)
			// A terminal failure overrides running states and the proposal from this
			// worker, parked or not (a cancelled Goal fails its parked proposals).
			if ((t.Status == StatusProposed || t.Status == StatusAwaiting) && t.Worker == p.Worker) ||
				t.Status == StatusPending || t.Status == StatusReady || t.Status == StatusClaimed || t.Status == StatusRunning {
				// If there are other active workers, we shouldn't fail the ticket entirely yet
				if len(t.ActiveWorkers) == 0 {
					t.Status = StatusFailed
					t.FailedSeq = e.Seq
				} else {
					t.Status = StatusRunning
				}
			}
			t.LastActivity = e.Timestamp
			if p.Reason != "" {
				t.LastFailReason, t.LastFailOutput = p.Reason, p.Output
			}
			t.Worktree = p.Worktree // preserved checkout for a warm handoff ("" if none)
			t.endAttempt()
		}

	case api.ApprovalRequested:
		var p api.ApprovalRequestedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		// A verified proposal parks for a human decision.
		if t := s.Tickets[p.TicketID]; t != nil && t.Status == StatusProposed {
			t.Status = StatusAwaiting
			t.LastActivity = e.Timestamp
		}

	case api.ApprovalGranted:
		var p api.ApprovalGrantedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		// Approval returns the ticket to the merge queue, now flagged approved so
		// the queue performs the real verify+merge instead of another dry run.
		if t := s.Tickets[p.TicketID]; t != nil && t.Status == StatusAwaiting {
			t.Status = StatusProposed
			t.Approved = true
			t.DecidedSeq = e.Seq
			t.LastActivity = e.Timestamp
		}

	case api.ApprovalDenied:
		var p api.ApprovalDeniedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil && t.Status == StatusAwaiting {
			t.Status = StatusFailed
			t.Rejected = true
			t.DecidedSeq = e.Seq
			t.FailedSeq = e.Seq
			t.LastActivity = e.Timestamp
		}

	case api.GoalBudgetExceeded:
		var p api.GoalBudgetExceededPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if g := s.Goals[p.GoalID]; g != nil {
			g.BudgetExceeded = true
		}

	case api.GoalAmended:
		var p api.GoalAmendedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if g := s.Goals[p.GoalID]; g != nil && p.Guidance != "" {
			g.Amendments = append(g.Amendments, p.Guidance)
		}

	case api.GoalCancelled:
		var p api.GoalCancelledPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		// The first cancel is the one that counts; a repeat changes nothing.
		if g := s.Goals[p.GoalID]; g != nil && !g.Cancelled {
			g.Cancelled = true
			g.CancelledSeq = e.Seq
		}

	case api.Delivered:
		var p api.DeliveredPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if g := s.Goals[p.GoalID]; g != nil {
			g.Delivered = true
			g.DeliveredLocal = p.Local
			g.PRURL = p.URL
			g.DeliveryError = ""
			g.DeliveryFailedSeq = 0
		}

	case api.DeliveryFailed:
		var p api.DeliveryFailedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if g := s.Goals[p.GoalID]; g != nil {
			g.DeliveryError = p.Reason
			g.DeliveryFailedSeq = e.Seq
		}

	case api.RegressionEscaped:
		// Observational only: the broader Shadow set failed on a commit the Gate
		// accepted. The merge stands; this feeds the regression-escape-rate
		// metric. No state transition, but it must replay cleanly (total Apply).

	case api.WorkerStalled:
		// Advisory; the WorkerRestarted event performs the reset.

	case api.WorkerRestarted:
		var p api.WorkerRestartedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil {
			t.ActiveWorkers = removeWorker(t.ActiveWorkers, p.Worker)
			// Only mark the ticket as ready if it hasn't progressed past running
			if len(t.ActiveWorkers) == 0 && (t.Status == StatusPending || t.Status == StatusReady || t.Status == StatusClaimed || t.Status == StatusRunning) {
				t.Status = StatusReady
			}
			t.Worker = ""
			t.Branch, t.Commit, t.Trace = "", "", ""
			t.LastActivity = e.Timestamp
			t.endAttempt()
			// Carry the failure forward: the next attempt gets to see what went
			// wrong, and repeated identical failures trip the crash-loop breaker
			// instead of quietly burning the whole attempt budget.
			if p.Reason != "" {
				t.AgentFailures++
				t.AgentErrored = true
				if p.Reason == t.LastFailReason {
					t.SameFailCount++
				} else {
					t.LastFailReason = p.Reason
					t.SameFailCount = 1
				}
				t.LastFailOutput = p.Reason
			}
		}

	case api.WorkInterrupted:
		var p api.WorkInterruptedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil {
			t.ActiveWorkers = removeWorker(t.ActiveWorkers, p.Worker)
			if len(t.ActiveWorkers) == 0 && (t.Status == StatusClaimed || t.Status == StatusRunning) {
				t.Status = StatusReady
			}
			// Not an attempt at the task that failed: it is not counted as one, and
			// what the last failed attempt left to learn from stays.
			t.Attempts = max(t.Attempts-1, 0)
			t.Worker = ""
			t.endAttempt()
			t.Interrupted, t.Checkout = p.Kind, p.Worktree
			switch p.Kind {
			case api.InterruptCrashed:
				t.Crashes++
			case api.InterruptKilled:
				t.AgentDeaths++
			}
			t.LastActivity = e.Timestamp
		}
		if p.Agent != "" && (p.Kind == api.InterruptSignedOut || !p.Until.IsZero()) {
			if s.Agents == nil {
				s.Agents = map[string]*AgentHold{}
			}
			h := s.Agents[p.Agent]
			if h == nil {
				h = &AgentHold{}
				s.Agents[p.Agent] = h
			}
			// Several workers meet the same outage at once; that is one hold.
			if !e.Timestamp.Before(h.Until) {
				h.Count++
			}
			h.Kind, h.Reason, h.Until, h.Seq = p.Kind, p.Reason, p.Until, e.Seq
		}

	case api.TicketInvalidated:
		var p api.TicketInvalidatedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil {
			t.ActiveWorkers = removeWorker(t.ActiveWorkers, p.Worker)
			// Reset the ticket so the DAG can re-evaluate its readiness.
			// It may be blocked if upstream assumptions have changed.
			if t.Status == StatusReady || t.Status == StatusClaimed || t.Status == StatusRunning {
				t.Status = StatusPending
			}
			t.Worker = ""
			t.Branch, t.Commit, t.Trace = "", "", ""
			t.endAttempt()
			t.LastActivity = e.Timestamp
			if p.Reason != "" {
				t.LastFailReason = "invalidated: " + p.Reason
			}
		}

	case api.TicketAmended:
		var p api.TicketAmendedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if t := s.Tickets[p.TicketID]; t != nil {
			if p.Title != "" {
				t.Title = p.Title
			}
			if p.Guidance != "" {
				t.Amendments = append(t.Amendments, p.Guidance)
			}
			t.LastActivity = e.Timestamp
		}

	case api.BudgetExhausted:
		var p api.BudgetExhaustedPayload
		if err := e.DecodePayload(&p); err != nil {
			return err
		}
		if s.BudgetsExhausted == nil {
			s.BudgetsExhausted = map[string]int{}
		}
		s.BudgetsExhausted[BudgetWindow(p.Scope, p.Day)] = e.Seq

	case api.SessionObserved:
		if err := s.applySessionObserved(e); err != nil {
			return err
		}
	case api.SessionChecked:
		if err := s.applySessionChecked(e); err != nil {
			return err
		}

	default:
		return fmt.Errorf("state: unknown event type %q (seq %d)", e.Type, e.Seq)
	}

	if id, c, ok := ChargeOf(e); ok {
		s.charge(id, c)
	}
	s.LastSeq = e.Seq
	return nil
}

// --- Queries --------------------------------------------------------------

// orderedTickets returns tickets in creation order.
func (s *State) orderedTickets() []*Ticket {
	out := make([]*Ticket, 0, len(s.TicketOrder))
	for _, id := range s.TicketOrder {
		if t := s.Tickets[id]; t != nil {
			out = append(out, t)
		}
	}
	return out
}

// DepsSatisfied reports whether every dependency of the ticket is complete.
func (s *State) DepsSatisfied(t *Ticket) bool {
	for _, dep := range t.DependsOn {
		if !s.ticketComplete(dep) {
			return false
		}
	}
	return true
}

// ticketComplete reports whether a dependency is fully done: merged directly,
// or decomposed with every descendant complete. The graph is a DAG (enforced
// at creation), so the recursion terminates.
func (s *State) ticketComplete(id string) bool {
	d := s.Tickets[id]
	if d == nil {
		return false
	}
	switch d.Status {
	case StatusMerged:
		return true
	case StatusDecomposed:
		for _, c := range d.Children {
			if !s.ticketComplete(c) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// ticketDead reports whether a dependency can never complete: it has terminally
// failed, or it decomposed into a subtree containing a dead descendant. An
// unknown id is not provably dead (it may still be created by emergent work).
func (s *State) ticketDead(id string) bool {
	d := s.Tickets[id]
	if d == nil {
		return false
	}
	switch d.Status {
	case StatusFailed:
		return true
	case StatusDecomposed:
		for _, c := range d.Children {
			if s.ticketDead(c) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// DeadDependency returns the id of a dependency that can never complete, if any.
func (s *State) DeadDependency(t *Ticket) string {
	for _, dep := range t.DependsOn {
		if s.ticketDead(dep) {
			return dep
		}
	}
	return ""
}

// Blocked returns non-terminal tickets that can never become ready because a
// dependency has terminally failed. The reconciler fails these to preserve
// liveness — no ticket waits forever on dead work. Order is deterministic.
func (s *State) Blocked() []*Ticket {
	var out []*Ticket
	for _, t := range s.orderedTickets() {
		if t.Status.IsTerminal() {
			continue
		}
		if s.DeadDependency(t) != "" {
			out = append(out, t)
		}
	}
	return out
}

// TicketForKey returns the ticket ID an idempotency key currently maps to, if
// any. The Scheduler uses it so an emergent child whose key already names a
// ticket is adopted rather than re-created (which state.Apply would dedupe to a
// no-op, leaving the parent waiting on a ticket that never appears).
func (s *State) TicketForKey(key string) (string, bool) {
	id, ok := s.KeyToTicket[key]
	return id, ok
}

// WouldCycle reports whether adding the given edges (ticket id -> dependency
// ids) to the current dependency graph would introduce a cycle. The Scheduler
// uses this to reject emergent decompositions that would deadlock the graph.
func (s *State) WouldCycle(extra map[string][]string) bool {
	adj := make(map[string][]string, len(s.Tickets))
	for id, t := range s.Tickets {
		adj[id] = t.DependsOn
	}
	for n, deps := range extra {
		adj[n] = append(append([]string(nil), adj[n]...), deps...)
	}
	return HasCycle(adj)
}

// HasCycle reports whether the directed graph adj (node -> out-neighbors) has a
// cycle, via a three-color depth-first search. Nodes referenced only as
// neighbors are treated as having no out-edges.
func HasCycle(adj map[string][]string) bool {
	const (
		white = 0 // unvisited
		gray  = 1 // on the current DFS stack
		black = 2 // fully explored
	)
	color := make(map[string]int, len(adj))
	var visit func(n string) bool
	visit = func(n string) bool {
		color[n] = gray
		for _, m := range adj[n] {
			switch color[m] {
			case gray:
				return true
			case white:
				if visit(m) {
					return true
				}
			}
		}
		color[n] = black
		return false
	}
	for n := range adj {
		if color[n] == white && visit(n) {
			return true
		}
	}
	return false
}

// goalCancelled reports whether the ticket's Goal has been cancelled.
func (s *State) goalCancelled(t *Ticket) bool {
	g := s.Goals[t.GoalID]
	return g != nil && g.Cancelled
}

// NewlyReady returns pending tickets whose dependencies are now satisfied. The
// reconciler emits TicketReady for these. Order is deterministic (creation order).
// A cancelled Goal's tickets are never promoted.
func (s *State) NewlyReady() []*Ticket {
	var out []*Ticket
	for _, t := range s.orderedTickets() {
		if t.Status == StatusPending && s.DepsSatisfied(t) && !s.goalCancelled(t) {
			out = append(out, t)
		}
	}
	return out
}

// ReadyTickets returns tickets ready to dispatch, in creation order.
// This includes tickets already claimed/running if they have fewer than BestOfN active workers.
// A cancelled Goal's tickets are never dispatched: no new attempt, no retry.
func (s *State) ReadyTickets() []*Ticket {
	var out []*Ticket
	for _, t := range s.orderedTickets() {
		if (t.Status == StatusReady || t.Status == StatusClaimed || t.Status == StatusRunning) && !s.goalCancelled(t) {
			out = append(out, t)
		}
	}
	return out
}

// Proposed returns tickets awaiting the merge queue, in creation order.
func (s *State) Proposed() []*Ticket {
	var out []*Ticket
	for _, t := range s.orderedTickets() {
		if t.Status == StatusProposed {
			out = append(out, t)
		}
	}
	return out
}

// AwaitingApproval returns tickets parked for a human decision, in creation
// order. The Scheduler uses this to pause cleanly rather than spin when the
// only remaining work needs human approval (ADR 008).
func (s *State) AwaitingApproval() []*Ticket {
	var out []*Ticket
	for _, t := range s.orderedTickets() {
		if t.Status == StatusAwaiting {
			out = append(out, t)
		}
	}
	return out
}

// ActiveCount returns the number of active worker attempts (Best-of-N).
// Used by the concurrency governor as backpressure.
func (s *State) ActiveCount() int {
	n := 0
	for _, t := range s.Tickets {
		n += len(t.ActiveWorkers)
	}
	return n
}

// Settled reports whether no ticket remains in a non-terminal state. With at
// least one ticket present, this means the run is complete. It is the
// Scheduler's stop condition over tasks, not whether a Goal is done: a queued
// Goal has no task to count. Whether a Goal is done is its Complete condition
// (GoalConditions).
func (s *State) Settled() bool {
	for _, t := range s.Tickets {
		if !t.Status.IsTerminal() {
			return false
		}
	}
	return true
}

// Deliverable reports whether a Goal is ready for pull-request delivery (ADR
// 016): its tickets merged onto its own branch, every one of them is complete,
// and it is neither cancelled nor delivered yet. A Goal whose last delivery
// failed stays deliverable, so the next run retries it. A failed or partial
// Goal never is.
func (s *State) Deliverable(goalID string) bool {
	g := s.Goals[goalID]
	return g != nil && !g.Cancelled && !g.Delivered && g.Branch != "" && s.GoalComplete(goalID)
}

// GoalComplete reports whether a Goal has at least one ticket and every one of
// them is complete: merged, or decomposed into children that all are. It is
// success only — the Verified condition and the delivery precondition. Whether a
// Goal is done, successfully or not, is its Complete condition (GoalConditions).
func (s *State) GoalComplete(goalID string) bool {
	has := false
	for _, t := range s.Tickets {
		if t.GoalID != goalID {
			continue
		}
		if !s.ticketComplete(t.ID) {
			return false
		}
		has = true
	}
	return has
}

// GoalOutcome reports where a Goal stands, as one of the api.Outcome values,
// judged over its tickets:
//
//   - queued: it has no ticket yet — the Scheduler has not picked it up;
//   - awaiting_approval: any of its tickets is parked for a human decision;
//   - running: any of its tickets is still in flight, or all of its work
//     merged onto its Goal branch and delivery is pending (ADR 016);
//   - failed: none is in flight and some of its work can never land — a
//     ticket failed (the Gate, a human rejection, a dead dependency) — or its
//     budget tripped;
//   - merged: none is in flight and all of its work landed: every ticket
//     merged, or decomposed into children that all did;
//   - delivered: its Goal branch was pushed and its pull request opened.
//
// Partial success is failed: a Goal decomposed into children, some merged and
// some failed, did not get what it asked for. What did merge stays merged, and
// callers can still list those commits. A Goal whose tickets are all terminal
// but whose decomposition names a child not on the log yet is running, since
// that work may still be created. An id that names no Goal reports "".
//
// A cancelled Goal is cancelled whatever its tickets say — the promise is that
// none of its work lands from the cancel on, even while an attempt already in
// flight is finishing.
func (s *State) GoalOutcome(goalID string) string {
	g := s.Goals[goalID]
	if g == nil {
		return ""
	}
	if g.Cancelled {
		return api.OutcomeCancelled
	}
	if g.Delivered {
		return api.OutcomeDelivered
	}
	var hasTickets, awaiting, inFlight, dead bool
	complete := true
	for _, t := range s.Tickets {
		if t.GoalID != goalID {
			continue
		}
		hasTickets = true
		switch {
		case t.Status == StatusAwaiting:
			awaiting = true
		case !t.Status.IsTerminal():
			inFlight = true
		case s.ticketDead(t.ID):
			dead = true
		}
		if !s.ticketComplete(t.ID) {
			complete = false
		}
	}
	switch {
	case !hasTickets:
		return api.OutcomeQueued
	case awaiting:
		return api.OutcomeAwaitingApproval
	case inFlight:
		return api.OutcomeRunning
	case complete && g.Branch != "":
		return api.OutcomeRunning // all merged onto the Goal branch; delivery pending
	case dead || g.BudgetExceeded:
		return api.OutcomeFailed
	case complete:
		return api.OutcomeMerged
	default:
		return api.OutcomeRunning
	}
}

// outcomeReasons names each settled outcome as the Complete condition's reason.
var outcomeReasons = map[string]string{
	api.OutcomeMerged:    "Merged",
	api.OutcomeDelivered: "Delivered",
	api.OutcomeFailed:    "Failed",
	api.OutcomeCancelled: "Cancelled",
}

// GoalConditions reports a Goal's lifecycle as the four api.Condition types, in
// the order Accepted, Verified, Delivered, Complete (ADR 020). The meaning of
// each status and reason is documented on api.Condition. Like GoalOutcome, whose
// precedence it follows, it is a pure function of the replayed state.
//
// LastTransitionTime is left zero: when a status last changed is a fact about
// the log's history, which a snapshot does not hold, so the caller replaying
// the log stamps it. An id that names no Goal reports nil.
//
// Complete is the one notion of a Goal being done: merged, delivered or failed,
// or cancelled with none of its tasks still in flight. StatusView.Settled and
// `aoa wait` both read it rather than restating the rule.
func (s *State) GoalConditions(goalID string) []api.Condition {
	g := s.Goals[goalID]
	if g == nil {
		return nil
	}
	outcome := s.GoalOutcome(goalID)
	verified := s.GoalComplete(goalID)
	var hasTickets, awaiting, inFlight, unchecked bool
	var failed, rejected *Ticket // the first of each, in creation order
	for _, id := range s.TicketOrder {
		t := s.Tickets[id]
		if t == nil || t.GoalID != goalID {
			continue
		}
		hasTickets = true
		switch {
		case t.Status == StatusAwaiting:
			awaiting = true
		case !t.Status.IsTerminal():
			inFlight = true
		case t.Status == StatusMerged:
			unchecked = unchecked || t.Unchecked
		case t.Status == StatusFailed:
			if failed == nil {
				failed = t
			}
			if t.Rejected && rejected == nil {
				rejected = t
			}
		}
	}
	cond := func(typ, status, reason, message string) api.Condition {
		return api.Condition{Type: typ, Status: status, Reason: reason, Message: message}
	}
	no := func(typ, reason, message string) api.Condition {
		return cond(typ, api.ConditionFalse, reason, message)
	}

	var accepted api.Condition
	switch {
	case hasTickets:
		accepted = cond(api.ConditionAccepted, api.ConditionTrue, "TasksCreated", "")
	case g.Cancelled:
		accepted = no(api.ConditionAccepted, "Cancelled", "")
	default:
		accepted = no(api.ConditionAccepted, "Queued", "")
	}

	var ver api.Condition
	switch {
	case verified && unchecked:
		ver = cond(api.ConditionVerified, api.ConditionUnknown, "NoChecks", "it all merged, but there was no Gate to test it")
	case verified:
		ver = cond(api.ConditionVerified, api.ConditionTrue, "AllMerged", "")
	case g.Cancelled:
		ver = no(api.ConditionVerified, "Cancelled", "")
	case !hasTickets:
		ver = no(api.ConditionVerified, "Queued", "")
	case awaiting:
		ver = no(api.ConditionVerified, "AwaitingApproval", "")
	case inFlight:
		ver = no(api.ConditionVerified, "WorkInProgress", "")
	case g.BudgetExceeded:
		ver = no(api.ConditionVerified, "BudgetExceeded", "")
	case rejected != nil:
		ver = no(api.ConditionVerified, "ApprovalDenied", rejected.ID+" was rejected at the approval gate")
	case failed != nil:
		msg := failed.ID + " failed"
		if failed.LastFailReason != "" {
			msg = failed.ID + ": " + failed.LastFailReason
		}
		ver = no(api.ConditionVerified, "TaskFailed", msg)
	default: // a decomposition names a child not on the log yet
		ver = no(api.ConditionVerified, "WorkInProgress", "")
	}

	var del api.Condition
	switch {
	case g.Delivered && g.PRURL != "":
		del = cond(api.ConditionDelivered, api.ConditionTrue, "PullRequestOpened", g.PRURL)
	case g.DeliveredLocal:
		del = cond(api.ConditionDelivered, api.ConditionTrue, "BranchReady", "on local branch "+g.Branch)
	case g.Delivered:
		del = cond(api.ConditionDelivered, api.ConditionTrue, "BranchPushed", "pushed "+g.Branch)
	case g.Cancelled:
		del = no(api.ConditionDelivered, "Cancelled", "")
	case g.DeliveryError != "":
		del = no(api.ConditionDelivered, "DeliveryFailed", g.DeliveryError)
	case g.Branch == "":
		del = cond(api.ConditionDelivered, api.ConditionUnknown, "NoGoalBranch", "")
	case verified:
		del = no(api.ConditionDelivered, "DeliveryPending", "")
	default:
		del = no(api.ConditionDelivered, "NotVerified", "")
	}

	var complete api.Condition
	switch {
	case outcome == api.OutcomeCancelled && (inFlight || awaiting):
		complete = no(api.ConditionComplete, "Cancelling", "")
	case outcomeReasons[outcome] != "":
		complete = cond(api.ConditionComplete, api.ConditionTrue, outcomeReasons[outcome], "")
	case outcome == api.OutcomeQueued:
		complete = no(api.ConditionComplete, "Queued", "")
	case outcome == api.OutcomeAwaitingApproval:
		complete = no(api.ConditionComplete, "AwaitingApproval", "")
	case verified && g.Branch != "" && g.DeliveryError != "":
		complete = no(api.ConditionComplete, "DeliveryFailed", "")
	case verified && g.Branch != "":
		complete = no(api.ConditionComplete, "DeliveryPending", "")
	default:
		complete = no(api.ConditionComplete, "WorkInProgress", "")
	}
	return []api.Condition{accepted, ver, del, complete}
}
