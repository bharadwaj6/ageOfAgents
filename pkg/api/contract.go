package api

import "time"

// ContractVersion is the version of the CLI's machine-readable output: the
// result types below, as the write verbs and `aoa status` print them with
// --json. Every result carries it in its "schema" field so a caller can tell
// which shape it is reading.
//
// Within a version, fields are only ever added — a caller must ignore fields it
// does not know. Renaming or removing a field, or changing what one means,
// bumps ContractVersion.
const ContractVersion = 1

// Decision values reported in [DecisionResult].
const (
	DecisionApproved = "approved"
	DecisionRejected = "rejected"
)

// SubmitResult is what `aoa goal --json` prints. Submitting with an idempotency
// key that is already on the log appends nothing: Duplicate is true, GoalID is
// the Goal the key already names, and Seq is the sequence number of that Goal's
// original GoalSubmitted event. Otherwise Seq is the event just appended.
type SubmitResult struct {
	Schema    int    `json:"schema"`
	GoalID    string `json:"goal_id"`
	Duplicate bool   `json:"duplicate"`
	Seq       int    `json:"seq"`
}

// AmendResult is what `aoa amend --json` prints. Seq is the sequence number of
// the GoalAmended event appended.
type AmendResult struct {
	Schema int    `json:"schema"`
	GoalID string `json:"goal_id"`
	Seq    int    `json:"seq"`
}

// DecisionResult is what `aoa approve --json` and `aoa reject --json` print.
// Decision is [DecisionApproved] or [DecisionRejected]. Repeating a decision
// already on the log appends nothing: AlreadyDecided is true and Seq is the
// sequence number of the original decision. Otherwise Seq is the event just
// appended.
type DecisionResult struct {
	Schema         int    `json:"schema"`
	TicketID       string `json:"ticket_id"`
	Decision       string `json:"decision"`
	Seq            int    `json:"seq"`
	AlreadyDecided bool   `json:"already_decided"`
}

// CancelResult is what `aoa cancel --json` prints. Cancelling a Goal already
// cancelled appends nothing: AlreadyCancelled is true and Seq is the sequence
// number of the original GoalCancelled. Otherwise Seq is the event just
// appended.
type CancelResult struct {
	Schema           int    `json:"schema"`
	GoalID           string `json:"goal_id"`
	Seq              int    `json:"seq"`
	AlreadyCancelled bool   `json:"already_cancelled"`
}

// Goal outcomes reported in [GoalView]. A Goal is queued until the Scheduler
// has created its first task, running while any of its tasks is still in
// flight, and awaiting_approval while any of them is parked for a human. Once
// none of its tasks can move without new input it is merged, when all of its
// work landed, or failed, when any of it did not.
//
// Failed includes partial success: a Goal decomposed into several tasks, some
// merged and some failed, is failed — the work it asked for is not all there —
// and the commits that did merge are still listed in [GoalView].Commits. A task
// a human rejected is a failed task, and a Goal whose token or cost budget
// tripped is failed once it settles, whatever merged before the trip.
//
// Cancelled overrides every other outcome from the moment the Goal is
// cancelled: none of its work will land from then on, even while an attempt
// already in flight is still finishing. Work that merged before the cancel
// stays merged and is still listed in [GoalView].Commits.
//
// In pull-request delivery mode (ADR 016) a Goal's tasks merge onto its own
// branch, and a Goal whose work has all merged there stays running until the
// branch is pushed and its pull request opened: then it is delivered. A failed
// delivery keeps it running, with [GoalView].DeliveryError saying why, until a
// later run delivers it.
const (
	OutcomeQueued           = "queued"
	OutcomeRunning          = "running"
	OutcomeAwaitingApproval = "awaiting_approval"
	OutcomeMerged           = "merged"
	OutcomeFailed           = "failed"
	OutcomeCancelled        = "cancelled"
	OutcomeDelivered        = "delivered"
)

// StatusView is what `aoa status --json` prints: a snapshot of every Goal on
// the Event Log, where it came from, and its outcome, as one JSON value.
//
// LastSeq is the seq of the last event the snapshot folds. A caller that wants
// to keep the snapshot current can resume from it with
// `aoa events --json --since <last_seq> --follow`.
//
// Settled is true when nothing more will happen without new input: every Goal
// is Complete (see [Condition]) — merged, delivered or failed, or cancelled with
// none of its tasks still in flight. A queued Goal or a task awaiting approval
// is not settled. An empty workspace is settled, with an empty Goals list.
//
// Goals are listed in submission order (the seq of their GoalSubmitted event).
// Budget is present only when a day budget is configured, and AgentsHeld only
// while some agent cannot be used.
type StatusView struct {
	Schema     int            `json:"schema"`
	LastSeq    int            `json:"last_seq"`
	Settled    bool           `json:"settled"`
	Goals      []GoalView     `json:"goals"`
	Totals     StatusTotals   `json:"totals"`
	MergeQueue MergeQueueView `json:"merge_queue"`
	Budget     *BudgetView    `json:"budget,omitempty"`
	AgentsHeld []AgentHeld    `json:"agents_held,omitempty"`
}

// AgentHeld is an agent the Scheduler gives no work for now (ADR 024). Kind says
// why, as in [WorkInterruptedPayload], and Reason is what the agent said. Until is
// when it is tried again, and is omitted for one that is signed out: that lasts
// until aoa is started again.
type AgentHeld struct {
	Name   string        `json:"name"`
	Kind   InterruptKind `json:"kind"`
	Reason string        `json:"reason,omitempty"`
	Until  time.Time     `json:"until,omitzero"`
}

// BudgetView is the workspace's day budget ([budget] in aoa.toml) as the
// Scheduler counts it (ADR 017): what the current UTC day has spent and how
// many Goals it started, against each limit. A limit of 0 is not set. It is
// absent when no day budget is configured.
//
// Exhausted is true once a limit is reached: past a spend limit nothing new
// starts today — no attempt, no Goal — and past the Goal limit no new Goal
// starts, while the Goals already started carry on.
type BudgetView struct {
	Day          string  `json:"day"`
	USDSpent     float64 `json:"usd_spent"`
	USDLimit     float64 `json:"usd_limit"`
	TokensSpent  int     `json:"tokens_spent"`
	TokensLimit  int     `json:"tokens_limit"`
	GoalsStarted int     `json:"goals_started"`
	GoalsLimit   int     `json:"goals_limit"`
	Exhausted    bool    `json:"exhausted"`
}

// GoalView is one Goal in a [StatusView].
//
// Source, Ref and By are the origin the submitter recorded (see
// GoalSubmittedPayload); Ref and By are omitted when none was given. Outcome is
// one of the Outcome constants. BudgetExceeded is true once the Goal's token or
// cost budget has tripped; no new work is dispatched for it after that.
//
// Tokens is every token its tasks consumed, failed and retried attempts
// included, and CostUSD prices them with the workspace's pricing table (0 when
// a model is unpriced). Amendments is the steering guidance appended to the
// Goal, oldest first. Commits lists the merged commits of its tasks, in task
// order — present on a failed Goal too, when part of its work merged.
//
// Branch, PRURL and DeliveryError are set only in pull-request delivery mode:
// the Goal branch its tasks merged onto, the pull request opened for it once
// delivered, and why the latest delivery attempt failed while it is still
// pending (cleared once it is delivered).
//
// Tickets lists the Goal's tasks in creation order, so a decomposed task comes
// before its children. It is empty, not absent, for a queued Goal.
//
// Conditions is the Goal's lifecycle as conditions (see [Condition]): always
// the four types, in the order Accepted, Verified, Delivered, Complete. Outcome
// stays the one-word summary; conditions add why, and since when.
type GoalView struct {
	ID             string       `json:"id"`
	Text           string       `json:"text"`
	Source         string       `json:"source"`
	Ref            string       `json:"ref,omitempty"`
	By             string       `json:"by,omitempty"`
	SubmittedAt    time.Time    `json:"submitted_at"`
	Outcome        string       `json:"outcome"`
	BudgetExceeded bool         `json:"budget_exceeded"`
	Tokens         int          `json:"tokens"`
	CostUSD        float64      `json:"cost_usd"`
	Amendments     []string     `json:"amendments,omitempty"`
	Commits        []string     `json:"commits,omitempty"`
	Branch         string       `json:"branch,omitempty"`
	PRURL          string       `json:"pr_url,omitempty"`
	DeliveryError  string       `json:"delivery_error,omitempty"`
	Graph          GraphView    `json:"graph"`
	Tickets        []TicketView `json:"tickets"`
	Conditions     []Condition  `json:"conditions"`
}

// Condition is one dimension of a Goal's lifecycle, in the shape
// Kubernetes-style runtimes already parse (ADR 020): a Type, a Status of True,
// False or Unknown, a machine-readable CamelCase Reason, a human Message where
// there is more to say, and LastTransitionTime — the timestamp of the event at
// which Status last changed. A change of Reason alone does not move it.
//
// The four types, and what True means:
//
//   - Accepted: the Scheduler has created the Goal's first task. False with
//     reason Queued until then (Cancelled if it was withdrawn first).
//   - Verified: every one of its tasks merged past the Gate. Unknown with reason
//     NoChecks when they all merged but no Gate was configured. False reasons:
//     Queued, WorkInProgress, AwaitingApproval, Cancelled, BudgetExceeded,
//     ApprovalDenied (a human rejected a task), TaskFailed (the Message names
//     the task and why).
//   - Delivered: its Goal branch was pushed (reason BranchPushed) and its pull
//     request opened (PullRequestOpened, the Message is its URL), or the local
//     branch is itself the delivery (BranchReady). Unknown with
//     reason NoGoalBranch while no work has merged onto a Goal branch, which is
//     every Goal outside pull-request delivery mode. False reasons:
//     DeliveryPending, DeliveryFailed (the Message is why), NotVerified (the
//     branch exists but its work is not all merged), Cancelled.
//   - Complete: nothing more happens to the Goal without new input — the one
//     to wait on. True with the outcome as its reason: Merged, Delivered, Failed
//     or Cancelled. False with Queued, WorkInProgress, AwaitingApproval,
//     DeliveryPending, DeliveryFailed, or Cancelling (cancelled, with an
//     attempt still finishing).
//
// Callers must treat an unknown Type or Reason as they would an unknown field:
// new ones may be added within a ContractVersion.
type Condition struct {
	Type               string    `json:"type"`
	Status             string    `json:"status"`
	Reason             string    `json:"reason"`
	Message            string    `json:"message,omitempty"`
	LastTransitionTime time.Time `json:"last_transition_time"`
}

// Condition types reported in [GoalView].Conditions.
const (
	ConditionAccepted  = "Accepted"
	ConditionVerified  = "Verified"
	ConditionDelivered = "Delivered"
	ConditionComplete  = "Complete"
)

// Condition statuses.
const (
	ConditionTrue    = "True"
	ConditionFalse   = "False"
	ConditionUnknown = "Unknown"
)

// DoResult is what `aoa do --json` prints when the run it started, or resumed,
// has stopped. RunID is also the id of the one Goal the run's tasks belong to,
// and Path the run's directory, an ordinary workspace every other command accepts
// as --path. Base is the commit the work started from, and Check the command
// each task had to pass, empty when there was none.
//
// Goal is that Goal: one ticket per task named on the command line, in order,
// and the Branch the ones that landed are on. Partial success is outcome failed
// with the landed tasks on the branch all the same.
//
// Interrupted is true when tasks are still unfinished, and Reason says why: a
// signal or a spending limit stopped the run, or no agent can be used for hours.
// `aoa do --resume` carries on with it.
type DoResult struct {
	Schema      int      `json:"schema"`
	RunID       string   `json:"run_id"`
	Path        string   `json:"path"`
	Base        string   `json:"base"`
	Check       string   `json:"check,omitempty"`
	Interrupted bool     `json:"interrupted,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	Goal        GoalView `json:"goal"`
}

// How a branch fared in [CombineResult].
const (
	CombineIn       = "combined"    // it is on the new branch
	CombineConflict = "conflict"    // it does not merge
	CombineBreaks   = "breaks"      // it merges, and then the check fails
	CombineEmpty    = "nothing_new" // all of it was there already
)

// CombineResult is what `aoa combine --json` prints. Base is the commit the
// branches were merged onto, and Check the command that had to pass, empty when
// there was none. Branch is the new local branch with the ones that work, omitted
// when there is nothing on it. Branches are in the order they were named.
type CombineResult struct {
	Schema   int              `json:"schema"`
	Base     string           `json:"base"`
	Check    string           `json:"check,omitempty"`
	Branch   string           `json:"branch,omitempty"`
	Branches []CombinedBranch `json:"branches"`
}

// CombinedBranch is one branch named to `aoa combine`, and the commit it was at.
//
// Status is one of the Combine constants. For a conflict, Files are the ones in
// conflict and With the branches already in that changed them too, empty when it
// was the base that did. For one that breaks, Output is the end of what the check
// printed, and With the branches that were in already, provided the check passes
// with this one alone: it is empty when the branch is broken by itself.
//
// Uncommitted is true when the branch's worktree holds changes that are not
// committed, which are not included.
type CombinedBranch struct {
	Name        string   `json:"name"`
	Commit      string   `json:"commit"`
	Status      string   `json:"status"`
	With        []string `json:"with,omitempty"`
	Files       []string `json:"files,omitempty"`
	Output      string   `json:"output,omitempty"`
	Uncommitted bool     `json:"uncommitted,omitempty"`
}

// GraphView is the shape of a Goal's task graph: MaxDepth is the deepest
// decomposition level reached (0 when nothing was decomposed) and MaxFanOut the
// most children any one task was split into.
type GraphView struct {
	MaxDepth  int `json:"max_depth"`
	MaxFanOut int `json:"max_fan_out"`
}

// TicketView is one task in a [GoalView].
//
// Status is the task's lifecycle stage: pending, ready, claimed, running,
// proposed, awaiting (parked for approval), merged, failed or decomposed (split
// into child tasks, which carry the work). Attempts counts dispatches and
// Tokens every token they consumed. Depth is the decomposition level; tasks
// created from the Goal itself are 0.
//
// Commit is the merged commit when Status is merged, and the candidate commit
// under verification or review when Status is proposed or awaiting; it is
// omitted otherwise. FailReason and Worktree are set only when Status is
// failed: why, and the preserved checkout of the last attempt for a human to
// take over (omitted when none was kept). Rejected is true when the failure was
// a human rejecting the proposal.
type TicketView struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Attempts   int    `json:"attempts"`
	Tokens     int    `json:"tokens"`
	Depth      int    `json:"depth"`
	Commit     string `json:"commit,omitempty"`
	FailReason string `json:"fail_reason,omitempty"`
	Worktree   string `json:"worktree,omitempty"`
	Rejected   bool   `json:"rejected,omitempty"`
	// FailOutput is the end of what the Gate printed when it last rejected the
	// task, or what the project's hooks said when they refused its commit: why a
	// failed task failed, where FailReason only names the command.
	FailOutput string `json:"fail_output,omitempty"`
	// Unchecked is true when the task merged with no Gate commands configured, so
	// nothing tested it.
	Unchecked bool `json:"unchecked,omitempty"`
	// CostUSD is what its attempts cost, priced as in [GoalView].
	CostUSD float64 `json:"cost_usd"`
	// Agent is the Backend that made its latest attempt, omitted before the first.
	Agent string `json:"agent,omitempty"`
}

// StatusTotals sums a [StatusView] across every Goal. Tokens and CostUSD are
// the run's whole spend, priced as in [GoalView]. WallSeconds is the time from
// the first event on the log to the last. Goals and Tickets count what exists;
// Merged, Failed and Awaiting count tasks in those states.
type StatusTotals struct {
	Tokens      int     `json:"tokens"`
	CostUSD     float64 `json:"cost_usd"`
	WallSeconds float64 `json:"wall_seconds"`
	Goals       int     `json:"goals"`
	Tickets     int     `json:"tickets"`
	Merged      int     `json:"merged"`
	Failed      int     `json:"failed"`
	Awaiting    int     `json:"awaiting"`
}

// MergeQueueView is how the merge queue behaved over the whole log: the most
// proposals waiting at once, and the mean and worst time a proposal waited for
// its verdict, in seconds. All zero when nothing was ever proposed.
type MergeQueueView struct {
	MaxDepth        int     `json:"max_depth"`
	WaitMeanSeconds float64 `json:"wait_mean_seconds"`
	WaitMaxSeconds  float64 `json:"wait_max_seconds"`
}
