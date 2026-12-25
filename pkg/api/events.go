// Package api is the public contract of the Age of Agents orchestrator. It
// holds two things external callers depend on:
//
//   - the event vocabulary: the append-only Event Log of these events is the
//     single source of truth (see docs/design/adr/001-event-sourced-truth.md),
//     and all runtime state is derived by replaying the event stream;
//   - the CLI's machine-readable contract: the result types the write verbs
//     print with --json (contract.go), versioned by [ContractVersion].
package api

import (
	"encoding/json"
	"fmt"
	"time"
)

// EventType identifies the kind of an [Event]. The set is deliberately small.
type EventType string

const (
	// GoalSubmitted: a human submitted an objective to decompose.
	GoalSubmitted EventType = "GoalSubmitted"
	// TicketCreated: a unit of work was added to the graph. May be emitted by
	// the initial decomposition or by a worker at runtime (emergent graph).
	TicketCreated EventType = "TicketCreated"
	// TicketDecomposed: a worker split a ticket into child tickets (emergent
	// decomposition) instead of proposing a change. The parent is terminal; the
	// children carry the work. Coordination is via the Shared Log (ADR 006).
	TicketDecomposed EventType = "TicketDecomposed"
	// TicketReady: a ticket's dependencies are all satisfied; it is dispatchable.
	TicketReady EventType = "TicketReady"
	// TicketClaimed: a worker took ownership of a ready ticket.
	TicketClaimed EventType = "TicketClaimed"
	// WorkStarted: a worker began executing in its isolated worktree.
	WorkStarted EventType = "WorkStarted"
	// Heartbeat: a liveness signal from an active worker.
	Heartbeat EventType = "Heartbeat"
	// ProposalSubmitted: a worker produced a candidate change for the merge queue.
	ProposalSubmitted EventType = "ProposalSubmitted"
	// VerificationPassed: the objective verifier accepted a proposal.
	VerificationPassed EventType = "VerificationPassed"
	// VerificationFailed: the objective verifier rejected a proposal.
	VerificationFailed EventType = "VerificationFailed"
	// Merged: a verified proposal was merged into the integration branch.
	Merged EventType = "Merged"
	// TicketFailed: a ticket could not be completed (terminal for the attempt).
	TicketFailed EventType = "TicketFailed"
	// WorkerStalled: the failure detector flagged a worker with no progress.
	WorkerStalled EventType = "WorkerStalled"
	// WorkerRestarted: a stalled worker's ticket was reset for a fresh attempt.
	WorkerRestarted EventType = "WorkerRestarted"
	// WorkInterrupted: an attempt stopped part way for a reason that says nothing
	// about the task: its agent became unusable, or aoa itself was stopped or
	// died (ADR 024). It is not counted against the ticket, and what it had done
	// is kept for the next attempt to carry on from.
	WorkInterrupted EventType = "WorkInterrupted"
	// ApprovalRequested: a proposal passed the Gate (dry-run) and is parked for a
	// human decision before it may merge (optional human-in-the-loop gate, ADR 008).
	ApprovalRequested EventType = "ApprovalRequested"
	// ApprovalGranted: a human approved a parked proposal; it may now merge.
	ApprovalGranted EventType = "ApprovalGranted"
	// ApprovalDenied: a human rejected a parked proposal; the ticket fails.
	ApprovalDenied EventType = "ApprovalDenied"
	// GoalBudgetExceeded: a Goal reached its per-Goal token budget; the spend
	// governor stopped dispatching its remaining work (circuit breaker).
	GoalBudgetExceeded EventType = "GoalBudgetExceeded"
	// RegressionEscaped: a merge passed the Gate but a broader Shadow test set
	// failed on it — a verification blind spot. Observational (the merge stands);
	// it feeds the regression-escape-rate metric.
	RegressionEscaped EventType = "RegressionEscaped"
	// GoalAmended: a human appended steering guidance to a Goal mid-run. Future
	// dispatches (and retries) carry the amended context; running workers are not
	// preempted. Feeds the stale_spec_drift diagnose signal.
	GoalAmended EventType = "GoalAmended"
	// GoalCancelled: a human (or the front door acting for one) withdrew a Goal.
	// None of its work may land after this: the Scheduler dispatches nothing more
	// for it and fails every task of it that is not in flight, parked proposals
	// included; an attempt already running finishes and its proposal is failed.
	GoalCancelled EventType = "GoalCancelled"
	// Delivered: in pull-request delivery mode (ADR 016), a complete Goal's
	// branch was pushed and its pull request opened. Recorded once per Goal.
	Delivered EventType = "Delivered"
	// DeliveryFailed: pushing a complete Goal's branch or opening its pull
	// request failed. The Goal stays pending delivery; the next run retries.
	DeliveryFailed EventType = "DeliveryFailed"
	// StateSnapshot: a compaction event containing the full derived state.
	// Replay-only: nothing emits it since compaction was removed, but replay
	// still restores state from one so that older logs keep folding.
	StateSnapshot EventType = "StateSnapshot"
	// TicketInvalidated: a worker detected that a ticket's upstream dependencies or
	// assumptions have changed, making its current state invalid. The DAG should
	// re-evaluate its readiness. Emitted only when a Backend sets
	// agent.Result.Invalidated, which no shipped backend does.
	TicketInvalidated EventType = "TicketInvalidated"
	// TicketAmended: a worker updated a ticket's parameters or instructions dynamically,
	// usually because of discoveries during execution. Emitted only when a
	// Backend sets agent.Result.AmendedTitle or AmendedGuidance, which no
	// shipped backend does.
	TicketAmended EventType = "TicketAmended"
	// BudgetExhausted: a run or day budget held work back (ADR 017). Past a
	// spend limit the Scheduler dispatches no new attempt and starts no new
	// Goal; past a Goal limit it starts no new Goal. Attempts already running
	// finish. Recorded once per scope per window: once per run, once per UTC day.
	BudgetExhausted EventType = "BudgetExhausted"
	// SessionObserved: `aoa sessions` looked at a git worktree it did not
	// create — an agent session started outside aoa — and recorded what git
	// shows of it (ADR 022). Observational: nothing is dispatched, verified or
	// merged because of it. Removed marks a worktree that has since gone.
	SessionObserved EventType = "SessionObserved"
	// SessionChecked: the Gate ran on an observed session's working tree. It
	// records whether that tree was green at that fingerprint; it merges
	// nothing and says nothing about the integration branch.
	SessionChecked EventType = "SessionChecked"
)

// Event is the append-only log envelope. Seq is assigned by the ledger on
// append; callers leave it zero when constructing events.
type Event struct {
	Seq       int             `json:"seq"`
	Type      EventType       `json:"type"`
	Timestamp time.Time       `json:"ts"`
	Actor     string          `json:"actor,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// NewEvent builds an Event of the given type, marshaling payload into the
// envelope. The payload may be nil for events that carry no data.
func NewEvent(typ EventType, actor string, payload any) (Event, error) {
	e := Event{Type: typ, Timestamp: time.Now().UTC(), Actor: actor}
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return Event{}, fmt.Errorf("marshal %s payload: %w", typ, err)
		}
		e.Payload = raw
	}
	return e, nil
}

// DecodePayload unmarshals the event payload into v.
func (e Event) DecodePayload(v any) error {
	if len(e.Payload) == 0 {
		return fmt.Errorf("event %s (seq %d) has no payload", e.Type, e.Seq)
	}
	if err := json.Unmarshal(e.Payload, v); err != nil {
		return fmt.Errorf("decode %s payload: %w", e.Type, err)
	}
	return nil
}

// TicketID extracts the ticket_id field from any payload that carries one.
// Returns the empty string when the payload is absent or has no ticket_id.
func (e Event) TicketID() string {
	if len(e.Payload) == 0 {
		return ""
	}
	var p struct {
		TicketID string `json:"ticket_id"`
	}
	if e.DecodePayload(&p) != nil {
		return ""
	}
	return p.TicketID
}

// --- Typed payloads -------------------------------------------------------

// GoalSubmittedPayload accompanies [GoalSubmitted]. Source names where the Goal
// came from ("human" when typed at the CLI, otherwise the entry point that
// produced it). IdempotencyKey, when set, makes re-submitting the same logical
// Goal a no-op — an at-least-once source such as a redelivered webhook can
// safely replay without forking a second Goal (ADR 010). Ref and By record the
// Goal's origin for whoever reports back on it.
type GoalSubmittedPayload struct {
	GoalID         string `json:"goal_id"`
	Text           string `json:"text"`
	Source         string `json:"source,omitempty"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// Ref points at the Goal's origin: a URL (an issue, a PR comment) or a
	// tracker reference such as "linear:ENG-123". Empty when there is none.
	Ref string `json:"ref,omitempty"`
	// By names who submitted the Goal (a username, a bot), as the submitter
	// reported it. Empty when unknown; aoa never guesses an identity.
	By string `json:"by,omitempty"`
}

// TicketCreatedPayload accompanies [TicketCreated]. IdempotencyKey makes
// re-creating the same logical ticket a no-op (see ADR 001). DependsOn lists
// ticket IDs that must complete before this ticket becomes ready.
type TicketCreatedPayload struct {
	TicketID       string   `json:"ticket_id"`
	GoalID         string   `json:"goal_id"`
	Title          string   `json:"title"`
	DependsOn      []string `json:"depends_on,omitempty"`
	IdempotencyKey string   `json:"idempotency_key"`
	CreatedBy      string   `json:"created_by,omitempty"` // worker id for emergent tickets
	Depth          int      `json:"depth,omitempty"`      // decomposition depth; root tickets are 0
}

// TicketDecomposedPayload accompanies [TicketDecomposed]. Children are the
// ticket IDs the worker created (also emitted as [TicketCreated] events); the
// parent ticket becomes terminal.
type TicketDecomposedPayload struct {
	TicketID string   `json:"ticket_id"`
	Worker   string   `json:"worker,omitempty"`
	Children []string `json:"children"`
	Tokens   int      `json:"tokens,omitempty"`   // LLM tokens the decomposition consumed (0 when unknown)
	Model    string   `json:"model,omitempty"`    // model that produced the decomposition, for per-model cost
	CostUSD  float64  `json:"cost_usd,omitempty"` // cost the harness reported for it (0 when it reports none)
}

// TicketReadyPayload accompanies [TicketReady].
type TicketReadyPayload struct {
	TicketID string `json:"ticket_id"`
}

// TicketClaimedPayload accompanies [TicketClaimed].
type TicketClaimedPayload struct {
	TicketID string `json:"ticket_id"`
	Worker   string `json:"worker"`
}

// WorkStartedPayload accompanies [WorkStarted].
type WorkStartedPayload struct {
	TicketID string `json:"ticket_id"`
	Worker   string `json:"worker"`
	Worktree string `json:"worktree"`
	Agent    string `json:"agent,omitempty"`   // the Backend doing the work
	Resumed  bool   `json:"resumed,omitempty"` // Worktree still holds an interrupted attempt's work
}

// HeartbeatPayload accompanies [Heartbeat].
type HeartbeatPayload struct {
	TicketID string `json:"ticket_id"`
	Worker   string `json:"worker"`
	// PID and Started name the harness process, on the Heartbeat sent when it
	// starts: a process outlives an aoa that is killed, and must be stopped
	// before anyone else works in its worktree. Started is the system's own
	// rendering of the start time, since a PID alone may be another process by
	// then.
	PID     int    `json:"pid,omitempty"`
	Started string `json:"started,omitempty"`
}

// ProposalSubmittedPayload accompanies [ProposalSubmitted].
type ProposalSubmittedPayload struct {
	TicketID string  `json:"ticket_id"`
	Worker   string  `json:"worker"`
	Branch   string  `json:"branch"`
	Commit   string  `json:"commit"`
	Summary  string  `json:"summary,omitempty"` // one-line description of the change, for dependents' context
	Trace    string  `json:"trace,omitempty"`
	Tokens   int     `json:"tokens,omitempty"`   // LLM tokens the work consumed (0 when unknown)
	Model    string  `json:"model,omitempty"`    // model that produced the change, for per-model cost
	CostUSD  float64 `json:"cost_usd,omitempty"` // cost the harness reported for the work (0 when it reports none)
}

// VerificationPassedPayload accompanies [VerificationPassed]. Tree is the
// content the Gate ran against (see [VerificationFailedPayload]). Unchecked is
// true when the Gate had no commands to run, so nothing about the content was
// tested: the merge goes ahead, but no reader may call the work verified.
type VerificationPassedPayload struct {
	TicketID  string `json:"ticket_id"`
	Worker    string `json:"worker"`
	Tree      string `json:"tree,omitempty"`
	Unchecked bool   `json:"unchecked,omitempty"`
}

// VerificationFailedPayload accompanies [VerificationFailed].
type VerificationFailedPayload struct {
	TicketID string `json:"ticket_id"`
	Worker   string `json:"worker"`
	Reason   string `json:"reason"`
	Output   string `json:"output,omitempty"`
	// Tree is the git tree hash of the exact content the Gate ran against: the
	// post-merge state, not the proposal's commit. Tree hashes are
	// content-addressed, so two Gate runs over identical content carry the same
	// Tree however their commits differ (branch, author, timestamp). That is what
	// lets a replay tell "the Gate contradicted itself" from "the retry fixed
	// it" — see the flaky_gate mode in internal/diagnose. Empty when unknown,
	// including in every log written before this field existed.
	Tree string `json:"tree,omitempty"`
}

// MergedPayload accompanies [Merged]. Branch is the Goal branch the proposal
// merged into in pull-request delivery mode (ADR 016); it is empty in local
// mode, where the merge lands on the adopted repository's checked-out branch.
type MergedPayload struct {
	TicketID string `json:"ticket_id"`
	Worker   string `json:"worker"`
	Commit   string `json:"commit"`
	Branch   string `json:"branch,omitempty"`
}

// TicketFailedPayload accompanies [TicketFailed]. Worktree, when set, is the
// preserved checkout of the agent's last attempt — kept on disk for a human to
// inspect or take over (warm handoff on terminal failure). Tokens/Model charge
// the failed attempt's spend to the Goal so the governor sees budget burned by
// work that never reached a proposal.
type TicketFailedPayload struct {
	TicketID string `json:"ticket_id"`
	Worker   string `json:"worker,omitempty"`
	Reason   string `json:"reason"`
	// Output is the Gate's combined output when a verification failure was what
	// ended the ticket, or git's and the project's hooks' when they refused the
	// commit or the merge. Without it a terminal failure records only which command
	// failed, so an infrastructure fault and a genuinely broken patch are
	// indistinguishable after the fact.
	Output string `json:"output,omitempty"`
	// Tree is the content the Gate ran against when a Gate verdict was what ended
	// the ticket, as in [VerificationFailedPayload]. Empty for every other reason
	// a ticket fails (a cancelled Goal, a merge conflict), where no Gate ran.
	Tree     string  `json:"tree,omitempty"`
	Worktree string  `json:"worktree,omitempty"`
	Tokens   int     `json:"tokens,omitempty"`   // LLM tokens the failed attempt consumed (0 when unknown)
	Model    string  `json:"model,omitempty"`    // model that consumed them, for per-model cost
	CostUSD  float64 `json:"cost_usd,omitempty"` // cost the harness reported for the attempt (0 when it reports none)
}

// WorkerStalledPayload accompanies [WorkerStalled].
type WorkerStalledPayload struct {
	TicketID string `json:"ticket_id"`
	Worker   string `json:"worker"`
}

// InterruptKind says why an attempt was interrupted.
type InterruptKind string

const (
	// InterruptLimit: the agent reached its usage limit.
	InterruptLimit InterruptKind = "limit"
	// InterruptSignedOut: the agent is not signed in, or its key was refused.
	InterruptSignedOut InterruptKind = "signed_out"
	// InterruptOutage: the agent could not reach its model, or the model could
	// not take the work: no network, an overloaded or failing service.
	InterruptOutage InterruptKind = "outage"
	// InterruptKilled: the agent's process died of a signal that aoa did not send:
	// somebody or the system killed it, or it crashed.
	InterruptKilled InterruptKind = "killed"
	// InterruptStopped: aoa was told to stop.
	InterruptStopped InterruptKind = "stopped"
	// InterruptCrashed: the aoa process running the attempt died. Recorded by the
	// next one.
	InterruptCrashed InterruptKind = "crashed"
)

// WorkInterruptedPayload accompanies [WorkInterrupted].
type WorkInterruptedPayload struct {
	TicketID string        `json:"ticket_id"`
	Worker   string        `json:"worker"`
	Agent    string        `json:"agent,omitempty"` // the Backend that was doing the work
	Kind     InterruptKind `json:"kind"`
	Reason   string        `json:"reason,omitempty"`   // what the agent said
	Worktree string        `json:"worktree,omitempty"` // where the unfinished work is, when there is any
	// Until is when Agent is tried again, for any ticket. Zero when the agent is
	// not what stopped the work, and for InterruptSignedOut, which lasts until aoa
	// is started again.
	Until   time.Time `json:"until,omitzero"`
	Tokens  int       `json:"tokens,omitempty"`   // LLM tokens the attempt consumed (0 when unknown)
	Model   string    `json:"model,omitempty"`    // model that consumed them, for per-model cost
	CostUSD float64   `json:"cost_usd,omitempty"` // cost the harness reported for the attempt (0 when it reports none)
}

// WorkerRestartedPayload accompanies [WorkerRestarted]. Tokens/Model charge a
// retried attempt's spend to the Goal; a restart driven by the Stall Detector
// (rather than a failed attempt) leaves them zero.
type WorkerRestartedPayload struct {
	TicketID string `json:"ticket_id"`
	Worker   string `json:"worker"`
	// Reason is why the attempt was abandoned (agent error, no changes, commit
	// failure, timeout). Without it a retried attempt recorded nothing about its
	// own failure: the next attempt re-ran an identical prompt, and crash-loop
	// detection — which keys on repeated identical reasons — could never fire on
	// anything but a Gate rejection.
	Reason  string  `json:"reason,omitempty"`
	Tokens  int     `json:"tokens,omitempty"`   // LLM tokens the abandoned attempt consumed (0 when unknown)
	Model   string  `json:"model,omitempty"`    // model that consumed them, for per-model cost
	CostUSD float64 `json:"cost_usd,omitempty"` // cost the harness reported for the attempt (0 when it reports none)
}

// ApprovalRequestedPayload accompanies [ApprovalRequested]. Commit is the
// dry-run merge commit the human is being asked to approve (informational).
type ApprovalRequestedPayload struct {
	TicketID string `json:"ticket_id"`
	Worker   string `json:"worker,omitempty"`
	Commit   string `json:"commit,omitempty"`
}

// ApprovalGrantedPayload accompanies [ApprovalGranted].
type ApprovalGrantedPayload struct {
	TicketID string `json:"ticket_id"`
	By       string `json:"by,omitempty"`     // who approved (e.g. a username)
	Reason   string `json:"reason,omitempty"` // why, when the approver said
}

// ApprovalDeniedPayload accompanies [ApprovalDenied].
type ApprovalDeniedPayload struct {
	TicketID string `json:"ticket_id"`
	By       string `json:"by,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// GoalBudgetExceededPayload accompanies [GoalBudgetExceeded]. SpentTokens is the
// Goal's cumulative token spend at the moment the budget tripped. A Goal may trip
// on either ceiling: Limit is the token ceiling (0 when the trip was on cost),
// LimitUSD the dollar ceiling (0 when the trip was on tokens). SpentUSD is the
// priced spend at the trip, and is 0 when no [pricing] table covers the models used.
type GoalBudgetExceededPayload struct {
	GoalID      string  `json:"goal_id"`
	SpentTokens int     `json:"spent_tokens"`
	Limit       int     `json:"limit"`
	SpentUSD    float64 `json:"spent_usd,omitempty"`
	LimitUSD    float64 `json:"limit_usd,omitempty"`
}

// Budget scopes reported in [BudgetExhaustedPayload].
const (
	BudgetScopeRun = "run" // one `aoa run`: its --max-usd, --max-tokens, --max-goals
	BudgetScopeDay = "day" // one UTC day in the workspace: [budget] usd_per_day, tokens_per_day, goals_per_day
)

// BudgetExhaustedPayload accompanies [BudgetExhausted]. Scope is
// [BudgetScopeRun] or [BudgetScopeDay], and Day the UTC day (YYYY-MM-DD) a day
// budget covers. The Spent fields and Goals are the window's spend and Goal
// starts when it tripped; a Limit is 0 when that limit is not set.
type BudgetExhaustedPayload struct {
	Scope       string  `json:"scope"`
	Day         string  `json:"day,omitempty"`
	SpentUSD    float64 `json:"spent_usd"`
	LimitUSD    float64 `json:"limit_usd,omitempty"`
	SpentTokens int     `json:"spent_tokens"`
	LimitTokens int     `json:"limit_tokens,omitempty"`
	Goals       int     `json:"goals"`
	LimitGoals  int     `json:"limit_goals,omitempty"`
}

// GoalAmendedPayload accompanies [GoalAmended]. Guidance is steering text
// appended to the Goal's effective context for subsequent dispatches.
type GoalAmendedPayload struct {
	GoalID   string `json:"goal_id"`
	Guidance string `json:"guidance"`
}

// GoalCancelledPayload accompanies [GoalCancelled]. By and Reason are recorded
// as the canceller gave them (who withdrew the Goal, and why — "issue closed").
type GoalCancelledPayload struct {
	GoalID string `json:"goal_id"`
	By     string `json:"by,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// DeliveredPayload accompanies [Delivered]. Commit is the Goal branch's tip
// that was pushed, and URL the pull request the opener reported (empty when
// no opener is configured and delivery is push only). Local is true when the
// branch itself is the delivery and nothing was pushed (ADR 023).
type DeliveredPayload struct {
	GoalID string `json:"goal_id"`
	Branch string `json:"branch"`
	Commit string `json:"commit"`
	URL    string `json:"url,omitempty"`
	Local  bool   `json:"local,omitempty"`
}

// DeliveryFailedPayload accompanies [DeliveryFailed]. Reason says what failed
// — the push or the opener — with the tail of the command's error output.
type DeliveryFailedPayload struct {
	GoalID string `json:"goal_id"`
	Branch string `json:"branch"`
	Reason string `json:"reason"`
}

// RegressionEscapedPayload accompanies [RegressionEscaped]. Reason is what the
// broader Shadow test set reported on the merge the Gate accepted.
type RegressionEscapedPayload struct {
	TicketID string `json:"ticket_id"`
	Worker   string `json:"worker,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// StateSnapshotPayload accompanies [StateSnapshot].
type StateSnapshotPayload struct {
	State json.RawMessage `json:"state"`
}

// TicketInvalidatedPayload accompanies [TicketInvalidated].
type TicketInvalidatedPayload struct {
	TicketID string `json:"ticket_id"`
	Worker   string `json:"worker,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// TicketAmendedPayload accompanies [TicketAmended].
type TicketAmendedPayload struct {
	TicketID string `json:"ticket_id"`
	Worker   string `json:"worker,omitempty"`
	Title    string `json:"title,omitempty"` // New title if amended
	Guidance string `json:"guidance,omitempty"`
}

// SessionObservedPayload accompanies [SessionObserved]. SessionID is derived
// from the worktree's path, so every observation of one worktree folds into
// one session. Files are repo-relative paths that differ from Base (committed,
// uncommitted and untracked); TestFiles is the subset that looks like a test
// or test fixture. Fingerprint changes whenever the tree's content does, so a
// check recorded against an older fingerprint is stale. LastChange is the
// newest commit or file modification git and the filesystem showed. When
// Removed is set the worktree is gone and only SessionID and Path are set.
type SessionObservedPayload struct {
	SessionID   string    `json:"session_id"`
	Path        string    `json:"path"`
	Branch      string    `json:"branch,omitempty"`
	Head        string    `json:"head,omitempty"`
	Base        string    `json:"base,omitempty"`
	Files       []string  `json:"files,omitempty"`
	TestFiles   []string  `json:"test_files,omitempty"`
	Dirty       bool      `json:"dirty,omitempty"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	LastChange  time.Time `json:"last_change,omitzero"`
	Removed     bool      `json:"removed,omitempty"`
}

// SessionCheckedPayload accompanies [SessionChecked]. Fingerprint is the
// session's fingerprint when the Gate started; AfterFingerprint is its
// fingerprint when the Gate finished, set only when the Gate's own untracked
// output was all that changed, so that output does not make the verdict stale.
// Command is the Gate as run, and Output the tail of what it printed.
type SessionCheckedPayload struct {
	SessionID        string `json:"session_id"`
	Fingerprint      string `json:"fingerprint"`
	AfterFingerprint string `json:"after_fingerprint,omitempty"`
	Passed           bool   `json:"passed"`
	Command          string `json:"command"`
	Output           string `json:"output,omitempty"`
}
