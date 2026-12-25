// Package orchestrator is the Scheduler — the single deterministic control loop
// that drives the whole system (docs/design/adr/003-flat-orchestrator-worker.md):
//
//	read(Event Log) -> replay -> diff desired vs actual -> act -> append events
//
// One controller, not eleven. It decomposes Goals into Tasks, promotes
// dependency-ready Tasks, dispatches Workers under a Concurrency Limit, drives
// the Gate-verified Merge Queue, and restarts stalled Workers. All coordination
// is plain Go (no LLM); only the work itself is done by the agent Backend.
package orchestrator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bharadwaj6/ageOfAgents/internal/agent"
	"github.com/bharadwaj6/ageOfAgents/internal/ledger"
	"github.com/bharadwaj6/ageOfAgents/internal/mergequeue"
	"github.com/bharadwaj6/ageOfAgents/internal/proc"
	"github.com/bharadwaj6/ageOfAgents/internal/state"
	"github.com/bharadwaj6/ageOfAgents/internal/worktree"
	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// Options configures an Orchestrator. Zero values fall back to sane defaults.
type Options struct {
	Concurrency        int                     // max Workers in flight (Concurrency Limit); default 4
	MaxAttempts        int                     // attempts per Task before failing; default 2
	BestOfN            int                     // max concurrent attempts per Task (Best-of-N parallel generation); default 1
	Conventions        string                  // injected into every agent prompt (Conventions)
	WorktreeBase       string                  // where per-ticket worktrees live; default <repo>/.git/aoa-worktrees
	StallTimeout       time.Duration           // no-progress timeout for the Stall Detector; default 2m
	AgentTimeout       time.Duration           // hard ceiling on one agent attempt; default 30m
	PollInterval       time.Duration           // how long Run waits between passes while workers are busy; default 100ms
	HeartbeatInterval  time.Duration           // how often a running Worker signals liveness; default 30s
	MaxPasses          int                     // safety bound on Scheduler passes in Run; default 1000
	MaxGraphDepth      int                     // max emergent decomposition depth (graph governor); default 5
	MaxTicketsPerGoal  int                     // max tickets a single Goal may spawn (graph governor); default 64
	MaxFanOut          int                     // max NEW children one decomposition may emit (graph governor); default 8
	MaxTokensPerGoal   int                     // per-Goal token budget; the spend governor stops a Goal past it; 0 = unlimited
	MaxUsdPerGoal      float64                 // per-Goal USD budget; 0 = unlimited
	Pricing            map[string]float64      // maps model ID to USD per million tokens
	RequireApproval    bool                    // park each verified proposal for human approval before merge (ADR 008)
	RetryBackoff       time.Duration           // base wait before re-dispatching a failed ticket (exponential per attempt); 0 = off
	CrashLoopThreshold int                     // N identical-reason verify failures in a row → give up even under MaxAttempts; default 3
	Delivery           Delivery                // pull-request delivery (ADR 016); the zero value is local mode
	RunBudget          state.Budget            // this run's limits (aoa run --max-usd/--max-tokens/--max-goals); zero = none
	Fallbacks          []agent.Backend         // who takes over from the Backend given to New, in order (ADR 024)
	MaxAgentWait       time.Duration           // how long Run waits when no agent can be used; default 6h, past a 5-hour limit
	OnWait             func(*UnavailableError) // told each time Run starts to wait for an agent, and what for; may be nil
	RunSince           int                     // the run's window: events with a greater seq (the last seq when it started)
	DayBudget          state.Budget            // the [budget] limits per UTC day; zero = none
	Now                func() time.Time
	Sleep              func(time.Duration) // injectable for tests; default time.Sleep
	// draining is a test seam: when set, the Scheduler calls it with the IDs of
	// the proposals it is about to drain, and reloads them if it returns true,
	// so a test can hold the merge queue until a known set of proposals is on
	// the log. Workers are not joined before a drain (ADR 013), so a barrier on
	// the Worker side cannot do this. nil = no-op.
	draining func(proposed []string) (reload bool)
}

// Orchestrator owns one run of the control loop.
type Orchestrator struct {
	led    *ledger.Ledger
	repo   *worktree.Repo
	agents []agent.Backend // in order of preference, at least one
	mq     *mergequeue.Queue
	opt    Options

	// since is the last seq when the current Run began; the Scheduler goroutine's
	// alone. An agent found signed out before it is asked again.
	since int

	// workers tracks dispatch goroutines. Dispatch is asynchronous across passes
	// (ADR 013), so the WaitGroup belongs to the Orchestrator rather than to one
	// pass, and Run joins it before returning so no worker outlives the call.
	workers sync.WaitGroup
	// dispatching counts, per ticket, the dispatch goroutines currently running.
	//
	// Ticket.ActiveWorkers is not sufficient on its own: it is derived from the
	// log, and a goroutine that has started but not yet appended TicketClaimed
	// contributes nothing to it. With dispatch synchronous that window was
	// invisible; asynchronous it is real, and it caused two distinct bugs the
	// suite caught immediately — Run reporting a stall while a worker was
	// starting, and the same ticket being dispatched twice because it still
	// looked unclaimed. Entries are added synchronously, before the goroutine
	// starts, so the window cannot exist.
	dispatching map[string]int

	mu        sync.Mutex
	worktrees map[string]*worktree.Worktree
	// verifiedBase is the commit local-mode ticket worktrees are cut from: the
	// integration branch as the Gate last left it. HEAD is not safe to cut from,
	// because the merge queue holds an unverified candidate merge on it for as
	// long as the Gate runs — minutes, for a real test suite — and a worktree
	// cut in that window inherits a change the Gate may be about to roll back.
	// The Scheduler records HEAD here when no merge is in flight, and dispatch
	// goroutines read it instead. PR mode needs none of this: there worktrees
	// are cut from the Goal branch, which only a Gate pass advances (ADR 016).
	verifiedBase string
	noPush       string // see noPushConfig
	// dispatchErr holds the first error a dispatch goroutine could not report
	// any other way — an Event Log append that failed. dispatch has no error
	// return (it runs under a WaitGroup) and the log is the only channel it
	// has, so when the log itself is the thing that broke, the failure would
	// otherwise vanish. ReconcileOnce surfaces it after the wave joins.
	dispatchErr error

	// PR delivery mode only, both touched by the Scheduler goroutine alone.
	// branched holds the Goals whose branch this process has already cut (or
	// found), so the remote base is fetched once per Goal, not per dispatch.
	// deliveryTried holds the Goals delivery was attempted for in this Run, so a
	// failure is retried by the next Run rather than on every pass.
	branched      map[string]bool
	deliveryTried map[string]bool
}

// New builds an Orchestrator and fills in default options.
func New(led *ledger.Ledger, repo *worktree.Repo, backend agent.Backend, mq *mergequeue.Queue, opt Options) *Orchestrator {
	if opt.Concurrency <= 0 {
		opt.Concurrency = 4
	}
	if opt.MaxAttempts <= 0 {
		opt.MaxAttempts = 2
	}
	if opt.BestOfN <= 0 {
		opt.BestOfN = 1
	}
	if opt.StallTimeout <= 0 {
		opt.StallTimeout = 2 * time.Minute
	}
	// Deliberately not StallTimeout: a live Worker emits Heartbeat every
	// HeartbeatInterval, so StallTimeout measures silence, not runtime. A real
	// agent attempt routinely runs far longer than 2m and must not be killed for
	// it. This is the ceiling that stops a hung CLI hanging the run forever.
	if opt.AgentTimeout <= 0 {
		opt.AgentTimeout = 30 * time.Minute
	}
	if opt.PollInterval <= 0 {
		opt.PollInterval = 100 * time.Millisecond
	}
	if opt.HeartbeatInterval <= 0 {
		opt.HeartbeatInterval = 30 * time.Second
	}
	if opt.MaxPasses <= 0 {
		opt.MaxPasses = 1000
	}
	if opt.MaxGraphDepth <= 0 {
		opt.MaxGraphDepth = 5
	}
	if opt.MaxTicketsPerGoal <= 0 {
		opt.MaxTicketsPerGoal = 64
	}
	if opt.MaxFanOut <= 0 {
		opt.MaxFanOut = 8
	}
	if opt.CrashLoopThreshold <= 0 {
		opt.CrashLoopThreshold = 3
	}
	if opt.MaxAgentWait <= 0 {
		opt.MaxAgentWait = 6 * time.Hour
	}
	if opt.WorktreeBase == "" {
		opt.WorktreeBase = filepath.Join(repo.Dir, ".git", "aoa-worktrees")
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Sleep == nil {
		opt.Sleep = time.Sleep
	}
	return &Orchestrator{
		led: led, repo: repo, mq: mq, opt: opt,
		agents:        append([]agent.Backend{backend}, opt.Fallbacks...),
		worktrees:     map[string]*worktree.Worktree{},
		branched:      map[string]bool{},
		deliveryTried: map[string]bool{},
	}
}

// Run reconciles repeatedly until the work is settled or no pass makes progress.
//
// Dispatch is asynchronous (ADR 013), so Run owns two things the old in-pass
// barrier used to provide for free: it must not mistake "workers are still
// running" for a stall, and it must join those workers before returning — on
// every path, including errors, so a failed run never leaks goroutines into the
// caller's process.
func (o *Orchestrator) Run(ctx context.Context) (err error) {
	defer func() {
		o.workers.Wait()
		// A worker that failed after the last pass read the log still has
		// something to say.
		if derr := o.takeDispatchErr(); derr != nil && err == nil {
			err = derr
		}
	}()

	// pass counts *productive* passes only. A pass spent waiting on an in-flight
	// worker, or on a retry backoff, does no reconciliation and must not consume
	// the budget: with the defaults that turned MaxPasses into an accidental
	// wall-clock timeout of MaxPasses x PollInterval — 100 seconds — and every
	// real agent takes longer than that. The bound still does its real job,
	// which is to stop a run that keeps emitting events without converging.
	o.deliveryTried = map[string]bool{} // each Run tries each pending delivery once
	if o.since, err = o.lastSeq(); err != nil {
		return err
	}
	if err := o.recoverOrphans(); err != nil {
		return err
	}
	var waitingFrom time.Time // when Run began to wait for an agent; zero when it is not
	for pass := 0; pass < o.opt.MaxPasses; {
		if err := ctx.Err(); err != nil {
			return err
		}
		before, err := o.lastSeq()
		if err != nil {
			return err
		}
		if err := o.ReconcileOnce(ctx); err != nil {
			return err
		}
		s, err := o.loadState()
		if err != nil {
			return err
		}
		if s.Settled() && o.allGoalsDecomposed(s) {
			return nil
		}
		if s.LastSeq == before {
			// No progress *yet* is not a stall while workers are still running:
			// they simply have not reached their first event. Wait for them
			// rather than declaring the run stuck.
			if o.anyInFlight() || s.ActiveCount() > 0 {
				o.opt.Sleep(o.opt.PollInterval)
				continue // waiting is not a pass
			}
			// No progress. If the only unsettled work is parked for human
			// approval, pause cleanly — a later `aoa approve` + `aoa run` resumes.
			if pausedForApproval(s) {
				return nil
			}
			// Work left unaffordable is not work that is stuck: a later run
			// under a fresh budget picks it up (ADR 017).
			if o.budgetPaused() {
				return nil
			}
			// Nobody to do the work now. Wait for the first agent to come back,
			// unless that is too long for a command to sit there, looking at the
			// log now and then: a Goal may be cancelled meanwhile.
			now := o.opt.Now()
			if e, waiting := o.awaitingAgent(s, now); waiting {
				begins := waitingFrom.IsZero()
				if begins {
					waitingFrom = now
				}
				if e.Until.IsZero() || e.Until.Sub(waitingFrom) > o.opt.MaxAgentWait {
					return e
				}
				if begins && o.opt.OnWait != nil {
					o.opt.OnWait(e)
				}
				o.nap(ctx, min(e.Until.Sub(now), waitLook))
				continue // waiting is not a pass
			}
			// If the only thing blocking progress is a retry backoff, wait for the
			// nearest ticket to become dispatchable rather than failing the run.
			if wait, ok := o.nextBackoffWait(s, now); ok {
				o.opt.Sleep(wait)
				continue // waiting is not a pass
			}
			return fmt.Errorf("orchestrator made no progress but work is unsettled (seq %d)", s.LastSeq)
		}
		pass++
		waitingFrom = time.Time{}
	}
	return fmt.Errorf("orchestrator exceeded %d passes", o.opt.MaxPasses)
}

// ReconcileOnce performs one full reconcile pass.
func (o *Orchestrator) ReconcileOnce(ctx context.Context) error {
	// 1. Decompose goals that have no tickets yet (a cancelled Goal never gets one).
	s, err := o.loadState()
	if err != nil {
		return err
	}
	// A budget that has been reached starts no new Goal: a Goal with no task
	// yet has spent nothing, so holding it back is the cheapest thing to do
	// (ADR 017). Goals already started carry on. Whether it also stops new
	// *attempts* is read again at step 3, where that decision is made.
	_, goalsLeft, err := o.budgetStop(s)
	if err != nil {
		return err
	}
	for _, g := range sortedGoals(s) {
		if goalsLeft == 0 {
			break // this window has started as many Goals as its budget allows
		}
		if !g.Cancelled && !o.goalHasTickets(s, g.ID) {
			if goalsLeft > 0 {
				goalsLeft--
			}
			if err := o.emit(api.TicketCreated, api.TicketCreatedPayload{
				TicketID:       g.ID + "-impl",
				GoalID:         g.ID,
				Title:          "Implement: " + g.Text,
				IdempotencyKey: g.ID + ":impl",
			}); err != nil {
				return err
			}
		}
	}

	// 1b. Cancellation: fail the work of cancelled Goals that is not in flight
	// before anything more is dispatched or merged.
	if s, err = o.loadState(); err != nil {
		return err
	}
	if err := o.enforceCancellations(ctx, s); err != nil {
		return err
	}

	// 1c. Spend governor: stop Goals that have exhausted their token or USD budget
	// before dispatching any more work (circuit breaker).
	if o.opt.MaxTokensPerGoal > 0 || o.opt.MaxUsdPerGoal > 0 {
		if s, err = o.loadState(); err != nil {
			return err
		}
		if err := o.enforceBudgets(s); err != nil {
			return err
		}
	}

	// 2. Promote dependency-ready tickets.
	if s, err = o.loadState(); err != nil {
		return err
	}
	for _, t := range s.NewlyReady() {
		if err := o.emit(api.TicketReady, api.TicketReadyPayload{TicketID: t.ID}); err != nil {
			return err
		}
	}

	// 3. Top the worker pool up to the concurrency governor with ready tickets.
	if s, err = o.loadState(); err != nil {
		return err
	}
	slots := o.opt.Concurrency - o.activeAttempts(s)
	// Spend is read *here*, after the state that found those free slots, and not
	// carried down from step 1: the pass re-reads the log several times in
	// between, and an attempt appends its charge before it releases its slot. Read
	// the other way round, a pass could see the slot a finished attempt freed
	// without the charge that freed it, and dispatch work the budget had already
	// paid out for — which is how a $1.00 run budget spent $1.60 with one worker
	// (#166). Reading spend last makes ADR 017's bound hold by construction: an
	// attempt is either still counted in activeAttempts above, or its charge is
	// already on the log this read sees.
	spendStopped, _, err := o.budgetStop(s)
	if err != nil {
		return err
	}
	if spendStopped {
		slots = 0 // the run or the day has spent its budget; attempts in flight finish
	}
	// The per-Goal budget is held to the same rule: the governor ran on step 1c's
	// read of the log, so a charge that landed since is checked again here, on the
	// state these tickets come from. The next pass's governor fails what is held.
	now := o.opt.Now()
	ready := slices.DeleteFunc(o.dispatchable(s.ReadyTickets(), now), func(t *state.Ticket) bool {
		tokens, usd := o.goalBudgetReached(s.Goals[t.GoalID])
		return tokens || usd || o.pickAgent(s, t, now) == nil
	})
	n := min(slots, len(ready))
	if n > 0 {
		// Record what the Gate has verified before this wave cuts its worktrees.
		// Here, with no merge in flight, HEAD is that commit; from step 4 below
		// until the Gate returns it is not.
		if err := o.markVerifiedBase(ctx); err != nil {
			return err
		}
	}
	for _, t := range ready[:max(n, 0)] {
		// PR mode: the task's worktree is cut from its Goal branch, which must
		// exist first. Failing here stops the pass before TicketClaimed, so no
		// attempt is burned.
		if o.goalBranches() {
			if err := o.ensureGoalBranch(ctx, t.GoalID); err != nil {
				return fmt.Errorf("goal %s: %w", t.GoalID, err)
			}
		}
		job := dispatchJob{
			ticketID: t.ID,
			goalID:   t.GoalID,
			title:    t.Title,
			goalText: goalText(s, t),
			depth:    t.Depth,
			attempt:  t.Attempts + 1, // this dispatch is the next attempt
			lastFail: t.LastFailOutput,
			noResult: t.AgentErrored,
			depCtx:   dependencyContext(s, t),
			agent:    o.pickAgent(s, t, now),
		}
		if o.opt.BestOfN == 1 { // several workers on one ticket cannot share a worktree
			job.checkout, job.unfinished = t.Checkout, unfinishedBecause[t.Interrupted]
		}
		if job.agent != nil && job.agent.Name() == t.Agent {
			job.deaths = t.AgentDeaths
		}
		o.workers.Add(1)
		o.markDispatching(job.ticketID, 1)
		go func() {
			defer o.workers.Done()
			defer o.markDispatching(job.ticketID, -1)
			o.dispatch(ctx, job)
		}()
	}
	// Deliberately not joined here (ADR 013). Waiting for the whole wave made
	// Concurrency a batch size rather than a pool, and made every proposal wait
	// for its slowest sibling before the merge queue below could look at it.
	// ActiveCount() above is the authoritative in-flight count, derived from the
	// log, so the next pass tops the pool back up. Run joins the workers.
	if err := o.takeDispatchErr(); err != nil {
		return err
	}

	// 4. Drain the merge queue for proposed tickets (serialized writes to main).
	// When several proposals are waiting and neither the approval gate nor a
	// Shadow set is in play, batch disjoint-file ones into a single Gate run;
	// otherwise process them one at a time (the approval/shadow paths need a
	// per-proposal Gate, and in PR mode a batch would span Goal branches).
	if s, err = o.loadState(); err != nil {
		return err
	}
	proposed := s.Proposed()
	if o.opt.draining != nil {
		ids := make([]string, len(proposed))
		for i, t := range proposed {
			ids[i] = t.ID
		}
		if o.opt.draining(ids) {
			if s, err = o.loadState(); err != nil {
				return err
			}
			proposed = s.Proposed()
		}
	}
	if len(proposed) > 1 && !o.opt.RequireApproval && len(o.mq.Shadow.Commands) == 0 && !o.goalBranches() {
		if proposed, err = o.dropCancelled(ctx, proposed); err != nil {
			return err
		}
		props := make([]mergequeue.Proposal, len(proposed))
		for i, t := range proposed {
			props[i] = mergequeue.Proposal{TicketID: t.ID, Worker: t.Worker, Branch: t.Branch}
		}
		outcomes, err := o.mq.ProcessBatch(ctx, props)
		if err != nil {
			return err
		}
		for i, t := range proposed {
			if ctx.Err() != nil && !outcomes[i].Merged {
				continue // stopped, not judged: the proposal waits for the next run
			}
			if err := o.applyMergeOutcome(ctx, t, outcomes[i]); err != nil {
				return err
			}
		}
	} else {
		for _, t := range proposed {
			if err := o.processProposal(ctx, t); err != nil {
				return err
			}
		}
	}

	// 4b. PR mode: push each Goal whose work is now complete on its branch and
	// open its pull request (ADR 016).
	if o.goalBranches() {
		if err := o.deliverReady(ctx); err != nil {
			return err
		}
	}

	// 5. Liveness: fail tickets that can never become ready because a
	// dependency has terminally failed (no ticket waits forever on dead work).
	if s, err = o.loadState(); err != nil {
		return err
	}
	for _, t := range s.Blocked() {
		dead := s.DeadDependency(t)
		if err := o.emit(api.TicketFailed, api.TicketFailedPayload{
			TicketID: t.ID, Worker: t.Worker, Reason: "dependency " + dead + " failed",
		}); err != nil {
			return err
		}
	}

	// 6. Failure detector: restart workers with no recent progress.
	if s, err = o.loadState(); err != nil {
		return err
	}
	for _, t := range detectStalled(s, o.opt.Now(), o.opt.StallTimeout) {
		// A worker of this process is alive whatever the clock says, and bounded by
		// AgentTimeout: after the machine slept, every one of them looks silent.
		if o.inFlightFor(t.ID) > 0 {
			continue
		}
		if err := o.emit(api.WorkerStalled, api.WorkerStalledPayload{TicketID: t.ID, Worker: t.Worker}); err != nil {
			return err
		}
		if err := o.emit(api.WorkerRestarted, api.WorkerRestartedPayload{TicketID: t.ID, Worker: t.Worker}); err != nil {
			return err
		}
		o.cleanupWorktree(ctx, t.ID, t.Checkout)
	}
	return nil
}

// usage is one agent attempt's spend, carried to whichever event records the
// attempt's outcome. The zero value means "nothing to charge" — the attempt
// failed before the agent ran, or the Backend reported no usage.
//
// One gap remains: a restart by the Stall Detector has no Result to charge.
// Either the attempt is still running in this process, and its own outcome
// event charges it when it returns, or its process died and what it spent was
// never reported to anyone.
type usage struct {
	tokens int
	model  string
	cost   float64 // what the harness reported; 0 when it reports none
}

// usageOf is the spend a Backend reported on res, successful or not.
func usageOf(res agent.Result) usage {
	return usage{tokens: res.Tokens, model: res.Model, cost: res.CostUSD}
}

type dispatchJob struct {
	ticketID string
	goalID   string
	title    string
	goalText string
	depth    int
	attempt  int
	lastFail string // verifier output from the prior attempt; empty on the first try
	noResult bool   // the prior attempt ended with nothing to verify; lastFail says why
	deaths   int    // times in a row that agent was killed while it worked on this
	depCtx   string // summaries of merged dependencies (blackboard read, ADR 006)
	agent    agent.Backend
	// checkout is the worktree of the interrupted attempt this one carries on
	// from, and unfinished why that stopped; empty when there is none.
	checkout, unfinished string
}

// markDispatching adjusts the in-flight count for a ticket.
func (o *Orchestrator) markDispatching(ticketID string, delta int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.dispatching == nil {
		o.dispatching = map[string]int{}
	}
	if o.dispatching[ticketID] += delta; o.dispatching[ticketID] <= 0 {
		delete(o.dispatching, ticketID)
	}
}

// inFlightFor reports how many dispatch goroutines are running for a ticket.
func (o *Orchestrator) inFlightFor(ticketID string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.dispatching[ticketID]
}

// anyInFlight reports whether any dispatch goroutine is running.
func (o *Orchestrator) anyInFlight() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.dispatching) > 0
}

// activeAttempts counts attempts in progress, reconciling the log against the
// goroutines actually running. Per ticket the two can disagree in both
// directions: a just-launched worker is in the map but not yet in the log, and a
// worker lost to a crashed earlier run is in the log with no goroutine behind it
// (which is what the Stall Detector exists to clean up). The larger of the two is
// the honest count in both cases.
func (o *Orchestrator) activeAttempts(s *state.State) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for id, t := range s.Tickets {
		n += max(len(t.ActiveWorkers), o.dispatching[id])
	}
	return n
}

// recordDispatchErr keeps the first error raised inside a dispatch goroutine so
// ReconcileOnce can return it once the wave joins.
func (o *Orchestrator) recordDispatchErr(err error) {
	if err == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.dispatchErr == nil {
		o.dispatchErr = err
	}
}

// takeDispatchErr returns and clears the recorded dispatch error.
func (o *Orchestrator) takeDispatchErr() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	err := o.dispatchErr
	o.dispatchErr = nil
	return err
}

// markVerifiedBase records the integration branch's current commit as the base
// local-mode worktrees are cut from. It reads HEAD, so it may only be called
// from the Scheduler goroutine at a point where no merge is in flight — any
// other moment risks recording an unverified candidate merge. In PR mode it
// does nothing: dispatchBase cuts from the Goal branch there.
func (o *Orchestrator) markVerifiedBase(ctx context.Context) error {
	if o.goalBranches() {
		return nil
	}
	sha, err := o.repo.Head(ctx)
	if err != nil {
		return fmt.Errorf("read verified base: %w", err)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.verifiedBase = sha
	return nil
}

// dispatchBase is what a new ticket worktree is cut from: the Goal branch in PR
// mode, which only a Gate pass advances (ADR 016), and the last commit the Gate
// verified in local mode. It is read from a dispatch goroutine, which runs
// concurrently with the merge queue, so it never resolves HEAD itself.
func (o *Orchestrator) dispatchBase(goalID string) string {
	if o.goalBranches() {
		return "refs/heads/" + goalBranch(goalID) // siblings' merged work included
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.verifiedBase == "" {
		// No pass has dispatched yet, so no merge has run either: HEAD is the
		// tip aoa adopted.
		return "HEAD"
	}
	return o.verifiedBase
}

// checks are the Gate's commands, for the agent to know and to run. In a sandbox
// they are for another machine than the one the agent is on.
func (o *Orchestrator) checks() [][]string {
	if o.mq == nil || o.mq.Verifier.Sandbox != "" {
		return nil
	}
	var out [][]string
	for _, c := range o.mq.Verifier.Commands {
		out = append(out, c)
	}
	return out
}

// noPushConfig is the git configuration of the agents, written by the first
// dispatch of a run. Getting their work out is aoa's job (ADR 016).
func (o *Orchestrator) noPushConfig(ctx context.Context) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.noPush == "" {
		path, err := filepath.Abs(filepath.Join(filepath.Dir(o.opt.WorktreeBase), "aoa-agents.gitconfig"))
		if err != nil {
			return "", fmt.Errorf("locate the agents' git configuration: %w", err)
		}
		if err := o.repo.WriteNoPushConfig(ctx, path); err != nil {
			return "", err
		}
		o.noPush = path
	}
	return o.noPush, nil
}

// dispatch runs one ticket attempt: claim -> worktree -> agent -> commit ->
// propose. Failures become a retry (WorkerRestarted) or, at the attempt cap, a
// terminal TicketFailed.
func (o *Orchestrator) dispatch(ctx context.Context, j dispatchJob) {
	worker := "worker/" + j.ticketID
	if err := o.emit(api.TicketClaimed, api.TicketClaimedPayload{TicketID: j.ticketID, Worker: worker}); err != nil {
		o.recordDispatchErr(fmt.Errorf("claim %s: %w", j.ticketID, err))
		return
	}

	// Resolved once: the branch may move while the attempt runs.
	base, err := o.repo.RevParse(ctx, o.dispatchBase(j.goalID))
	var wt *worktree.Worktree
	var unfinished bool
	if err == nil {
		wt, unfinished, err = o.workplace(ctx, j, base)
	}
	if err != nil {
		o.failAttempt(ctx, j, worker, failure{reason: fmt.Sprintf("worktree: %v", err)}, usage{})
		return
	}
	o.mu.Lock()
	o.worktrees[j.ticketID] = wt
	o.mu.Unlock()

	if err := o.emit(api.WorkStarted, api.WorkStartedPayload{
		TicketID: j.ticketID, Worker: worker, Worktree: wt.Path, Agent: j.agent.Name(), Resumed: unfinished,
	}); err != nil {
		// The worktree is already registered — drop it rather than leak it.
		o.cleanupWorktree(ctx, j.ticketID, "")
		o.recordDispatchErr(fmt.Errorf("start work on %s: %w", j.ticketID, err))
		return
	}

	// Bound the attempt. Without this the run's context is unbounded all the way
	// down to exec.CommandContext, so one wedged agent CLI hangs the whole run
	// with nothing to time it out — the Stall Detector cannot help, because it
	// only runs after the dispatch wave joins.
	noPush, err := o.noPushConfig(ctx)
	if err != nil {
		o.failAttempt(ctx, j, worker, failure{reason: err.Error()}, usage{})
		return
	}
	runCtx, cancelRun := context.WithTimeout(ctx, o.opt.AgentTimeout)
	stopHeartbeat := o.startHeartbeat(j.ticketID, worker)
	task := agent.Task{
		TicketID:    j.ticketID,
		Title:       j.title,
		Goal:        j.goalText,
		Worktree:    wt.Path,
		Conventions: o.opt.Conventions,
		Attempt:     j.attempt,
		LastFailure: j.lastFail,
		NoResult:    j.noResult,
		DepContext:  j.depCtx,
		Env:         []string{"GIT_CONFIG_GLOBAL=" + noPush},
		Checks:      o.checks(),
		Started: func(pid int) {
			if err := o.emit(api.Heartbeat, api.HeartbeatPayload{TicketID: j.ticketID, Worker: worker, PID: pid, Started: proc.Started(pid)}); err != nil {
				o.recordDispatchErr(fmt.Errorf("record the agent of %s: %w", j.ticketID, err))
			}
		},
	}
	if unfinished {
		task.Unfinished = j.unfinished
	}
	res, err := j.agent.Run(runCtx, task)
	stopHeartbeat()
	cancelRun()
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("timed out after %s: %w", o.opt.AgentTimeout, err)
		}
		// An attempt that errored has still spent: a Backend returns what it
		// spent with the error (a CLI's own report, even on a non-zero exit),
		// and it is charged like any other attempt. A harness killed by the
		// timeout before it printed anything has nothing to report.
		o.agentFailed(ctx, j, worker, err, usageOf(res))
		return
	}

	if res.AmendedTitle != "" || res.AmendedGuidance != "" {
		if err := o.emit(api.TicketAmended, api.TicketAmendedPayload{
			TicketID: j.ticketID,
			Worker:   worker,
			Title:    res.AmendedTitle,
			Guidance: res.AmendedGuidance,
		}); err != nil {
			// The agent's work is already done and about to be committed;
			// losing it over a failed bookkeeping append would waste the whole
			// attempt. Record the failure and carry on with the proposal.
			o.recordDispatchErr(fmt.Errorf("amend %s: %w", j.ticketID, err))
		}
	}

	if res.Invalidated {
		o.cleanupWorktree(ctx, j.ticketID, "")
		if err := o.emit(api.TicketInvalidated, api.TicketInvalidatedPayload{
			TicketID: j.ticketID,
			Worker:   worker,
			Reason:   res.InvalidatedReason,
		}); err != nil {
			o.recordDispatchErr(fmt.Errorf("invalidate %s: %w", j.ticketID, err))
		}
		return
	}

	// Emergent decomposition: the worker split this ticket into children rather
	// than editing code. Extend the graph via the Shared Log; nothing to commit.
	if len(res.Subtasks) > 0 {
		o.cleanupWorktree(ctx, j.ticketID, "")
		o.decompose(j, worker, res.Subtasks, usageOf(res))
		return
	}

	// The agent ran and burned tokens whether or not it produced a usable diff;
	// charge them on either failure path so the spend governor sees the burn.
	spent := usageOf(res)

	sha, changed, err := wt.Commit(ctx, commitMessage(j.title, j.ticketID))
	if err == nil && !changed {
		sha, changed, err = wt.Ahead(ctx, base) // the agent committed its work itself
	}
	if err != nil {
		o.failAttempt(ctx, j, worker, commitFailure(err, j.title, j.ticketID), spent)
		return
	}
	if !changed {
		reason := "agent produced no changes"
		if said := lastWords(res.Trace); said != "" {
			reason += "\nIt said: " + said // often why: it is done already, or cannot be
		}
		o.failAttempt(ctx, j, worker, failure{reason: reason}, spent)
		return
	}

	// The one append that must not vanish: without it the committed diff exists
	// on a branch that nothing will ever look at again.
	if err := o.emit(api.ProposalSubmitted, api.ProposalSubmittedPayload{
		TicketID: j.ticketID, Worker: worker, Branch: wt.Branch, Commit: sha, Summary: res.Summary, Trace: res.Trace,
		Tokens: spent.tokens, Model: spent.model, CostUSD: spent.cost,
	}); err != nil {
		o.recordDispatchErr(fmt.Errorf("propose %s (diff is on branch %s): %w", j.ticketID, wt.Branch, err))
	}
}

// lastWords is the end of what an agent said, where the outcome is.
func lastWords(trace string) string {
	const most = 600
	trace = strings.TrimSpace(trace)
	if len(trace) <= most {
		return trace
	}
	return "…" + strings.ToValidUTF8(trace[len(trace)-most:], "")
}

// subjectMax is the longest commit subject and pull request title aoa writes.
const subjectMax = 72

// firstSentence matches a sentence that is followed by another one. The dot of
// "e.g." or of a file's name does not end one.
var firstSentence = regexp.MustCompile(`^(.*?[^\s.]{2})[.!?]\s+[^\sa-z]`)

// commitMessage is what a task's work is committed as. It ends up in the user's
// history, so it says what was done: the first line of the task, as it was
// written, because only its author knows whether it is a fix or a feature. The
// rest of the task is what the agent was told, which the Event Log keeps. A first
// line that is too long for a subject is cut there and stands in full below it.
func commitMessage(title, ticketID string) string {
	line := strings.TrimSpace(strings.TrimPrefix(title, "Implement:"))
	line = strings.TrimSpace(strings.SplitN(line, "\n", 2)[0])
	subject, trailer := line, "Ticket: "+ticketID
	switch r := []rune(line); {
	case line == "":
		subject = ticketID
	case len(r) > subjectMax:
		if m := firstSentence.FindStringSubmatch(line); m != nil && len([]rune(m[1])) <= subjectMax {
			subject = m[1]
			break
		}
		// Back to the last whole word, without a mark that something is missing.
		subject = string(r[:subjectMax])
		if i := strings.LastIndex(subject, " "); i > 0 && r[subjectMax] != ' ' {
			subject = subject[:i]
		}
		subject = strings.TrimRight(subject, " ,;:-")
	}
	if line != "" && subject != line {
		return subject + "\n\n" + line + "\n\n" + trailer
	}
	return subject + "\n\n" + trailer
}

// commitFailure says why an attempt's work could not be committed. Changes that a
// hook of the project's refused, the agent can put right when it is told. The
// message is made from the task, so another attempt would only be refused again.
func commitFailure(err error, title, ticketID string) failure {
	var refused *worktree.CommitError
	if !errors.As(err, &refused) {
		return failure{reason: fmt.Sprintf("commit: %v", err)}
	}
	reason := "git could not commit the changes"
	if refused.Message {
		subject, _, _ := strings.Cut(commitMessage(title, ticketID), "\n")
		reason = `the project's commit rules refused the message "` + subject + `"`
	}
	return failure{reason: reason + "\n" + refused.Output, output: refused.Output, final: refused.Message}
}

// decompose turns a worker's proposed subtasks into child tickets on the Shared
// Log (emergent decomposition, ADR 006). It enforces the graph governors (depth
// and per-Goal ticket budgets) and rejects dependencies that are unknown or
// would create a cycle. A rejected decomposition fails the parent terminally —
// re-running the same worker would propose the same invalid graph. On success
// the parent becomes terminal (StatusDecomposed) and the children carry the work.
func (o *Orchestrator) decompose(j dispatchJob, worker string, subs []agent.Subtask, u usage) {
	s, err := o.loadState()
	if err != nil {
		// The agent's tokens are already spent and its decomposition is in hand.
		// Returning silently here left the ticket claimed-and-running forever,
		// recoverable only by the Stall Detector — surface it instead.
		o.recordDispatchErr(fmt.Errorf("decompose %s: load state: %w", j.ticketID, err))
		return
	}

	// Resolve batch-local handles to stable, globally-unique child ticket IDs.
	// Subtasks sharing an idempotency key collapse to one canonical child (the
	// same dedup state.Apply performs), so the emitted Children list never names
	// a ticket that was never created — otherwise the parent would wait forever
	// on a phantom child.
	localToID := make(map[string]string, len(subs))
	keyToID := make(map[string]string, len(subs))
	adopted := make(map[string]bool) // canonical IDs that already exist in state
	for _, st := range subs {
		if st.LocalID == "" {
			o.failDecompose(j, worker, u, "subtask missing local id")
			return
		}
		if _, dup := localToID[st.LocalID]; dup {
			o.failDecompose(j, worker, u, "duplicate subtask local id "+st.LocalID)
			return
		}
		if st.IdempotencyKey != "" {
			if id, seen := keyToID[st.IdempotencyKey]; seen {
				localToID[st.LocalID] = id // duplicate logical child within this batch
				continue
			}
			if id, exists := s.TicketForKey(st.IdempotencyKey); exists {
				// The key already names a ticket (e.g. a re-decomposition after a
				// crash, or shared work): adopt it instead of creating a phantom.
				localToID[st.LocalID] = id
				keyToID[st.IdempotencyKey] = id
				adopted[id] = true
				continue
			}
		}
		id := childID(j.ticketID, st.LocalID)
		localToID[st.LocalID] = id
		if st.IdempotencyKey != "" {
			keyToID[st.IdempotencyKey] = id
		}
	}

	type child struct {
		id, title, key string
		deps           []string
		adopt          bool // already exists in state; reference it, do not re-create
	}
	children := make([]child, 0, len(subs))
	childIDs := make([]string, 0, len(subs))
	newEdges := make(map[string][]string, len(subs))
	childSet := make(map[string]bool, len(subs))
	for _, id := range localToID {
		childSet[id] = true
	}
	for _, st := range subs {
		id := localToID[st.LocalID]
		if slices.Contains(childIDs, id) {
			continue // a collapsed duplicate; the canonical child is already queued
		}
		deps := make([]string, 0, len(st.DependsOn))
		for _, d := range st.DependsOn {
			if rid, ok := localToID[d]; ok {
				deps = append(deps, rid) // sibling reference
			} else {
				deps = append(deps, d) // existing ticket reference
			}
		}
		children = append(children, child{id: id, title: st.Title, key: st.IdempotencyKey, deps: deps, adopt: adopted[id]})
		childIDs = append(childIDs, id)
		if !adopted[id] {
			newEdges[id] = deps // adopted tickets keep their existing edges
		}
	}

	// Governor: bound emergent decomposition depth and per-Goal ticket count.
	if j.depth >= o.opt.MaxGraphDepth {
		o.failDecompose(j, worker, u, "decomposition depth budget exceeded")
		return
	}
	existing := 0
	for _, t := range s.Tickets {
		if t.GoalID == j.goalID {
			existing++
		}
	}
	added := 0
	for _, c := range children {
		if s.Tickets[c.id] == nil {
			added++
		}
	}
	if added > o.opt.MaxFanOut {
		o.failDecompose(j, worker, u, "decomposition fan-out budget exceeded")
		return
	}
	if existing+added > o.opt.MaxTicketsPerGoal {
		o.failDecompose(j, worker, u, "per-goal ticket budget exceeded")
		return
	}

	// Reject dangling dependencies (neither a sibling nor an existing ticket).
	for _, c := range children {
		for _, d := range c.deps {
			if !childSet[d] && s.Tickets[d] == nil {
				o.failDecompose(j, worker, u, "unknown dependency "+d)
				return
			}
		}
	}

	// Reject decompositions that would deadlock the graph.
	if s.WouldCycle(newEdges) {
		o.failDecompose(j, worker, u, "decomposition would create a cycle")
		return
	}

	// The children and the event that ends their parent are appended as one. A
	// reader must never find a child without the charge for creating it (it would
	// be dispatched past a spent Goal budget), nor a parent that names a child
	// the log does not hold.
	var events []api.Event
	add := func(typ api.EventType, payload any) error {
		ev, err := api.NewEvent(typ, "orchestrator", payload)
		if err != nil {
			return err
		}
		events = append(events, ev)
		return nil
	}
	for _, c := range children {
		if c.adopt {
			continue // already exists; it is referenced in Children, not re-created
		}
		if err := add(api.TicketCreated, api.TicketCreatedPayload{
			TicketID:       c.id,
			GoalID:         j.goalID,
			Title:          c.title,
			DependsOn:      c.deps,
			IdempotencyKey: c.key,
			CreatedBy:      worker,
			Depth:          j.depth + 1,
		}); err != nil {
			o.recordDispatchErr(fmt.Errorf("create child %s of %s: %w", c.id, j.ticketID, err))
			return
		}
	}
	if err := add(api.TicketDecomposed, api.TicketDecomposedPayload{
		TicketID: j.ticketID, Worker: worker, Children: childIDs, Tokens: u.tokens, Model: u.model, CostUSD: u.cost,
	}); err != nil {
		o.recordDispatchErr(fmt.Errorf("decompose %s: %w", j.ticketID, err))
		return
	}
	if _, err := o.led.Update(func([]api.Event) ([]api.Event, error) { return events, nil }); err != nil {
		o.recordDispatchErr(fmt.Errorf("decompose %s: %w", j.ticketID, err))
	}
}

// failDecompose terminally fails a parent whose proposed decomposition was
// rejected by a governor or graph check. The agent spent u producing it, and
// the failure charges that.
func (o *Orchestrator) failDecompose(j dispatchJob, worker string, u usage, reason string) {
	if err := o.emit(api.TicketFailed, api.TicketFailedPayload{
		TicketID: j.ticketID, Worker: worker, Reason: reason, Tokens: u.tokens, Model: u.model, CostUSD: u.cost,
	}); err != nil {
		// Dropping this leaves the parent running forever after its decomposition
		// was already rejected.
		o.recordDispatchErr(fmt.Errorf("fail decomposition of %s: %w", j.ticketID, err))
	}
}

// childID builds a stable, hierarchical ticket ID for an emergent child.
func childID(parentID, local string) string { return parentID + "/" + local }

// goalBudgetReached reports which of the per-Goal budgets g has spent. A Goal
// the log does not hold has spent nothing.
func (o *Orchestrator) goalBudgetReached(g *state.Goal) (tokens, usd bool) {
	if g == nil {
		return false, false
	}
	return o.opt.MaxTokensPerGoal > 0 && g.TokensSpent >= o.opt.MaxTokensPerGoal,
		o.opt.MaxUsdPerGoal > 0 && g.CostUSD(o.opt.Pricing) >= o.opt.MaxUsdPerGoal
}

// enforceBudgets is the spend governor (circuit breaker). Any Goal whose tickets
// have spent at least MaxTokensPerGoal tokens stops here: its not-yet-dispatched
// work (Pending/Ready) is failed so no further tokens are spent, while
// already-Proposed/Awaiting work is left to merge (its tokens are already
// charged). The trip is recorded once via GoalBudgetExceeded. Tokens spent in a
// pass that is already in flight may overshoot by up to one dispatch wave — the
// breaker bounds the *next* wave, which is the right granularity for a governor.
func (o *Orchestrator) enforceBudgets(s *state.State) error {
	for _, g := range sortedGoals(s) {
		spentUSD := g.CostUSD(o.opt.Pricing)
		tokenExceeded, usdExceeded := o.goalBudgetReached(g)
		if !tokenExceeded && !usdExceeded {
			continue
		}
		// One event records the trip, carrying whichever ceiling was breached
		// (both, when the Goal crossed them in the same pass). The unbreached
		// limit stays zero so a reader can tell which one fired.
		if !g.BudgetExceeded {
			p := api.GoalBudgetExceededPayload{GoalID: g.ID, SpentTokens: g.TokensSpent, SpentUSD: spentUSD}
			if tokenExceeded {
				p.Limit = o.opt.MaxTokensPerGoal
			}
			if usdExceeded {
				p.LimitUSD = o.opt.MaxUsdPerGoal
			}
			if err := o.emit(api.GoalBudgetExceeded, p); err != nil {
				return err
			}
		}
		reason := "goal token budget exceeded"
		if usdExceeded && !tokenExceeded {
			reason = "goal cost budget exceeded"
		}
		var doomed []*state.Ticket
		for _, t := range s.Tickets {
			if t.GoalID == g.ID && (t.Status == state.StatusPending || t.Status == state.StatusReady) {
				doomed = append(doomed, t)
			}
		}
		sort.Slice(doomed, func(i, j int) bool { return doomed[i].ID < doomed[j].ID })
		for _, t := range doomed {
			if err := o.emit(api.TicketFailed, api.TicketFailedPayload{
				TicketID: t.ID, Worker: t.Worker, Reason: reason,
				Worktree: o.preserveWorktree(t.ID, t.Checkout), // what an interrupted attempt left
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// enforceCancellations fails the work of cancelled Goals that is not in flight:
// pending and ready tickets, and proposals, parked for approval or not. The
// spend governor lets proposed work merge; a cancel must not, since it promises
// that none of the Goal's work lands. An attempt in flight (claimed, running, or
// launched and not yet claimed) is left to finish, and its proposal is failed on
// a later pass.
func (o *Orchestrator) enforceCancellations(ctx context.Context, s *state.State) error {
	for _, id := range s.TicketOrder {
		t := s.Tickets[id]
		if t == nil || t.Status.IsTerminal() || t.Status == state.StatusClaimed || t.Status == state.StatusRunning {
			continue
		}
		if g := s.Goals[t.GoalID]; g == nil || !g.Cancelled || o.inFlightFor(t.ID) > 0 {
			continue
		}
		if err := o.failCancelled(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

// dropCancelled fails each proposal whose Goal is cancelled per a fresh read of
// the log, and returns the rest to merge. The state a pass read at its start is
// stale by the time a later proposal reaches the queue — an earlier proposal's
// Gate can run for minutes — and a cancel appended meanwhile must still stop
// it. Only a cancel that lands once a merge is already executing is too late.
func (o *Orchestrator) dropCancelled(ctx context.Context, proposed []*state.Ticket) ([]*state.Ticket, error) {
	s, err := o.loadState()
	if err != nil {
		return nil, err
	}
	var keep []*state.Ticket
	for _, t := range proposed {
		if g := s.Goals[t.GoalID]; g != nil && g.Cancelled {
			if err := o.failCancelled(ctx, t); err != nil {
				return nil, err
			}
			continue
		}
		keep = append(keep, t)
	}
	return keep, nil
}

// failCancelled terminally fails a ticket whose Goal was cancelled. Nobody will
// take the work over, so its worktree is removed rather than preserved.
func (o *Orchestrator) failCancelled(ctx context.Context, t *state.Ticket) error {
	o.cleanupWorktree(ctx, t.ID, t.Checkout)
	return o.emit(api.TicketFailed, api.TicketFailedPayload{TicketID: t.ID, Worker: t.Worker, Reason: "goal cancelled"})
}

// processProposal verifies and merges a proposed ticket, or rejects it. When
// RequireApproval is set and the ticket is not yet approved, it instead dry-runs
// the Gate and parks the verified candidate for a human decision (ADR 008); the
// real verify+merge happens on a later pass once ApprovalGranted has returned
// the ticket to the queue. A ticket whose Goal has been cancelled is failed
// instead (dropCancelled).
//
// In PR mode (ADR 016) the queue works on the Goal branch: the repository is
// detached onto its tip, the unchanged verify → merge → roll back runs there,
// and only a merge that passed moves the branch, by compare-and-swap.
func (o *Orchestrator) processProposal(ctx context.Context, t *state.Ticket) error {
	if live, err := o.dropCancelled(ctx, []*state.Ticket{t}); err != nil || len(live) == 0 {
		return err
	}
	var tip string // PR mode: the Goal branch's tip the merge builds on
	if o.goalBranches() {
		if o.opt.Delivery.OwnTree {
			if err := o.repo.Scrub(ctx); err != nil {
				return fmt.Errorf("clean the merge worktree: %w", err)
			}
		}
		var err error
		if tip, err = o.repo.Detach(ctx, "refs/heads/"+goalBranch(t.GoalID)); err != nil {
			return fmt.Errorf("check out %s: %w", goalBranch(t.GoalID), err)
		}
	}
	if o.opt.RequireApproval && !t.Approved {
		out, err := o.mq.DryRun(ctx, mergequeue.Proposal{TicketID: t.ID, Worker: t.Worker, Branch: t.Branch})
		if ctx.Err() != nil {
			return ctx.Err() // stopped, not judged: the proposal waits for the next run
		}
		if err != nil {
			return o.rejectOrFail(ctx, t, t.Worker, fmt.Sprintf("merge queue: %v", err), "", out.Tree)
		}
		if !out.Verified {
			return o.rejectOrFail(ctx, t, t.Worker, out.Reason, out.Output, out.Tree)
		}
		// Candidate passed the Gate. Record the pass and park for approval; keep
		// the worktree alive so the real merge can reuse the branch.
		if err := o.emit(api.VerificationPassed, api.VerificationPassedPayload{
			TicketID: t.ID, Worker: t.Worker, Tree: out.Tree, Unchecked: len(o.mq.Verifier.Commands) == 0,
		}); err != nil {
			return err
		}
		return o.emit(api.ApprovalRequested, api.ApprovalRequestedPayload{TicketID: t.ID, Worker: t.Worker, Commit: out.MergeCommit})
	}

	out, err := o.mq.Process(ctx, mergequeue.Proposal{TicketID: t.ID, Worker: t.Worker, Branch: t.Branch})
	if ctx.Err() != nil && !out.Merged {
		return ctx.Err() // stopped, not judged: the proposal waits for the next run
	}
	if err != nil {
		// Infrastructure failure: treat as a failed attempt.
		return o.rejectOrFail(ctx, t, t.Worker, fmt.Sprintf("merge queue: %v", err), "", out.Tree)
	}
	if out.Merged && o.goalBranches() {
		// Before Merged is recorded, so the log never names a merge the branch
		// lacks. A crash in between re-merges idempotently on the next run.
		if err := o.repo.UpdateRef(ctx, "refs/heads/"+goalBranch(t.GoalID), out.MergeCommit, tip); err != nil {
			return fmt.Errorf("advance %s: %w", goalBranch(t.GoalID), err)
		}
	}
	return o.applyMergeOutcome(ctx, t, out)
}

// applyMergeOutcome turns a merge-queue Outcome into the right events: a merged
// proposal emits VerificationPassed + Merged (+ RegressionEscaped on a shadow
// miss); a rejected one re-readies or terminally fails the ticket. Shared by the
// single (Process) and batched (ProcessBatch) merge paths.
func (o *Orchestrator) applyMergeOutcome(ctx context.Context, t *state.Ticket, out mergequeue.Outcome) error {
	if out.Merged {
		if err := o.emit(api.VerificationPassed, api.VerificationPassedPayload{
			TicketID: t.ID, Worker: t.Worker, Tree: out.Tree, Unchecked: len(o.mq.Verifier.Commands) == 0,
		}); err != nil {
			return err
		}
		merged := api.MergedPayload{TicketID: t.ID, Worker: t.Worker, Commit: out.MergeCommit}
		if o.goalBranches() {
			merged.Branch = goalBranch(t.GoalID)
		}
		if err := o.emit(api.Merged, merged); err != nil {
			return err
		}
		// The Gate accepted the merge but the broader Shadow set caught a
		// regression: record the escape (observational; the merge stands).
		if out.RegressionEscaped {
			if err := o.emit(api.RegressionEscaped, api.RegressionEscapedPayload{TicketID: t.ID, Worker: t.Worker, Reason: out.ShadowReason}); err != nil {
				return err
			}
		}
		o.cleanupWorktree(ctx, t.ID, t.Checkout)
		return nil
	}
	return o.rejectOrFail(ctx, t, t.Worker, out.Reason, out.Output, out.Tree)
}

// pausedForApproval reports whether the run has no actionable work left and is
// only waiting on human approval — the signal for Run to return cleanly.
func pausedForApproval(s *state.State) bool {
	awaiting := 0
	for _, t := range s.Tickets {
		if t.Status.IsTerminal() {
			continue
		}
		if t.Status == state.StatusAwaiting {
			awaiting++
			continue
		}
		return false // some other non-terminal work is still actionable
	}
	return awaiting > 0
}

// rejectOrFail re-readies a ticket for another attempt, or fails it terminally
// once the attempt cap is reached. It also short-circuits a crash loop: the same
// verification failure repeated CrashLoopThreshold times means more attempts
// won't help, so it gives up early instead of burning more tokens (even when
// attempts remain). t reflects state *before* this rejection, so t.SameFailCount
// counts the prior identical failures.
//
// tree is the content the Gate ran against (empty when no Gate ran). Recording
// it on the rejection is what later lets a replay tell a Gate that contradicted
// itself from a retry that genuinely fixed the code — see internal/diagnose.
func (o *Orchestrator) rejectOrFail(ctx context.Context, t *state.Ticket, worker, reason, output, tree string) error {
	isLastWorker := len(t.ActiveWorkers) <= 1
	if isLastWorker && o.opt.CrashLoopThreshold > 0 && reason != "" && reason == t.LastFailReason &&
		t.SameFailCount+1 >= o.opt.CrashLoopThreshold {
		return o.emit(api.TicketFailed, api.TicketFailedPayload{
			TicketID: t.ID, Worker: worker,
			Reason:   fmt.Sprintf("crash loop: %s (×%d)", reason, t.SameFailCount+1),
			Output:   output,
			Tree:     tree,
			Worktree: o.preserveWorktree(t.ID, t.Checkout),
		})
	}
	if isLastWorker && t.Attempts >= o.opt.MaxAttempts {
		return o.emit(api.TicketFailed, api.TicketFailedPayload{
			TicketID: t.ID, Worker: worker, Reason: reason, Output: output, Tree: tree,
			Worktree: o.preserveWorktree(t.ID, t.Checkout),
		})
	}
	o.cleanupWorktree(ctx, t.ID, t.Checkout)
	return o.emit(api.VerificationFailed, api.VerificationFailedPayload{TicketID: t.ID, Worker: worker, Reason: reason, Output: output, Tree: tree})
}

// backoffFor returns how long a ticket must wait before its next attempt:
// exponential in the attempts already made, capped to avoid runaway waits. A
// zero base disables backoff entirely.
func backoffFor(base time.Duration, attempts int) time.Duration {
	if base <= 0 || attempts <= 0 {
		return 0
	}
	shift := attempts - 1
	if shift > 6 {
		shift = 6 // cap at base*64
	}
	return base << shift
}

// dispatchable filters out ready tickets still serving their retry backoff (a
// ticket re-readied by a failure waits backoffFor(attempts) from that failure,
// timestamped as LastActivity). Fresh tickets (no prior attempt) pass straight
// through, so backoff only ever delays retries.
func (o *Orchestrator) dispatchable(ready []*state.Ticket, now time.Time) []*state.Ticket {
	best := o.opt.BestOfN
	if best <= 0 {
		best = 1
	}
	out := make([]*state.Ticket, 0, len(ready))
	for _, t := range ready {
		// Count a launched-but-unclaimed dispatch, or this ticket is picked up
		// again on the very next pass and runs twice.
		active := max(len(t.ActiveWorkers), o.inFlightFor(t.ID))
		if active >= best {
			continue // ticket is fully saturated with workers
		}
		if o.opt.RetryBackoff > 0 && active == 0 {
			if d := backoffFor(o.opt.RetryBackoff, t.Attempts); d > 0 && now.Sub(t.LastActivity) < d {
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

// nextBackoffWait returns how long until the earliest ready ticket leaves its
// retry backoff, but only when backoff is the *sole* thing blocking progress —
// if any ready ticket is already dispatchable (or there are none), it reports
// false so Run treats a genuine stall as an error rather than sleeping.
func (o *Orchestrator) nextBackoffWait(s *state.State, now time.Time) (time.Duration, bool) {
	if o.opt.RetryBackoff <= 0 {
		return 0, false
	}
	wait := time.Duration(-1)
	for _, t := range s.ReadyTickets() {
		if len(t.ActiveWorkers) >= o.opt.BestOfN {
			continue
		}
		if len(t.ActiveWorkers) > 0 {
			return 0, false // dispatchable immediately (parallel attempt)
		}
		d := backoffFor(o.opt.RetryBackoff, t.Attempts)
		remaining := d - now.Sub(t.LastActivity)
		if d <= 0 || remaining <= 0 {
			return 0, false // something is dispatchable now; not a backoff stall
		}
		if wait < 0 || remaining < wait {
			wait = remaining
		}
	}
	if wait < 0 {
		return 0, false // no ready tickets at all
	}
	return wait, true
}

// failure is why an attempt ended without a proposal.
type failure struct {
	reason string
	output string // what a command had to say about it, if one did
	final  bool   // another attempt would end the same way
}

// failAttempt handles a dispatch-time failure (before a proposal existed). A
// retry cleans up the worktree; a terminal failure preserves it for a warm
// handoff (the human can inspect/take over the agent's attempt).
//
// An attempt cut short because the run was told to stop has not failed: it is
// interrupted, whatever error that surfaced as.
func (o *Orchestrator) failAttempt(ctx context.Context, j dispatchJob, worker string, f failure, u usage) {
	if ctx.Err() != nil {
		o.interrupt(j, worker, api.InterruptStopped, "aoa was stopped", time.Time{}, u)
		return
	}
	s, err := o.loadState()
	isLastWorker := true
	if err == nil && s.Tickets[j.ticketID] != nil {
		isLastWorker = len(s.Tickets[j.ticketID].ActiveWorkers) <= 1
	}

	if isLastWorker && (f.final || j.attempt >= o.opt.MaxAttempts) {
		if err := o.emit(api.TicketFailed, api.TicketFailedPayload{
			TicketID: j.ticketID, Worker: worker, Reason: f.reason, Output: f.output, Worktree: o.preserveWorktree(j.ticketID, ""),
			Tokens: u.tokens, Model: u.model, CostUSD: u.cost,
		}); err != nil {
			o.recordDispatchErr(fmt.Errorf("fail %s: %w", j.ticketID, err))
		}
		return
	}
	o.cleanupWorktree(ctx, j.ticketID, "")
	if err := o.emit(api.WorkerRestarted, api.WorkerRestartedPayload{
		TicketID: j.ticketID, Worker: worker, Reason: f.reason, Tokens: u.tokens, Model: u.model, CostUSD: u.cost,
	}); err != nil {
		o.recordDispatchErr(fmt.Errorf("restart %s: %w", j.ticketID, err))
	}
}

// startHeartbeat appends a Heartbeat for the ticket on an interval until the
// returned stop function is called. This is the Worker's liveness signal: each
// Heartbeat advances the ticket's LastActivity on replay, so the Stall Detector
// can tell an agent that is merely slow from one whose process died. Without it,
// liveness is inferred from the dispatch timestamp alone and any agent run longer
// than StallTimeout looks dead to the next process that reads the log.
//
// stop blocks until the goroutine has exited, so no Heartbeat can land after the
// event recording the attempt's outcome.
func (o *Orchestrator) startHeartbeat(ticketID, worker string) (stop func()) {
	done := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		tick := time.NewTicker(o.opt.HeartbeatInterval)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				_ = o.emit(api.Heartbeat, api.HeartbeatPayload{TicketID: ticketID, Worker: worker})
			}
		}
	}()
	return func() {
		close(done)
		<-exited
	}
}

// takeWorktree stops tracking a ticket's worktree and returns it, or nil when
// there is none. left is where the log says it is, for a worktree that was made
// by an earlier process.
func (o *Orchestrator) takeWorktree(ctx context.Context, ticketID, left string) *worktree.Worktree {
	o.mu.Lock()
	wt := o.worktrees[ticketID]
	delete(o.worktrees, ticketID)
	o.mu.Unlock()
	if wt == nil && left != "" {
		wt, _ = o.repo.OpenWorktree(ctx, left) // nil when it is gone already
	}
	return wt
}

func (o *Orchestrator) cleanupWorktree(ctx context.Context, ticketID, left string) {
	if wt := o.takeWorktree(ctx, ticketID, left); wt != nil {
		_ = o.repo.Remove(ctx, wt)
	}
}

// preserveWorktree drops the ticket from worktree tracking but leaves the
// checkout on disk, returning its path (empty if none). Used on terminal
// failure so a human can take over the agent's work (warm handoff).
func (o *Orchestrator) preserveWorktree(ticketID, left string) string {
	if wt := o.takeWorktree(context.Background(), ticketID, left); wt != nil {
		return wt.Path
	}
	return ""
}

// worktreePath is where the worktree for branch goes.
func (o *Orchestrator) worktreePath(branch string) string {
	return filepath.Join(o.opt.WorktreeBase, worktree.SanitizeBranch(branch))
}

// --- helpers --------------------------------------------------------------

func (o *Orchestrator) loadState() (*state.State, error) {
	events, err := o.led.Read()
	if err != nil {
		return nil, err
	}
	return state.Fold(events)
}

func (o *Orchestrator) lastSeq() (int, error) {
	s, err := o.loadState()
	if err != nil {
		return 0, err
	}
	return s.LastSeq, nil
}

func (o *Orchestrator) emit(typ api.EventType, payload any) error {
	ev, err := api.NewEvent(typ, "orchestrator", payload)
	if err != nil {
		return err
	}
	ev.Timestamp = o.opt.Now().UTC() // the clock every wait is measured by
	_, err = o.led.Append(ev)
	return err
}

func (o *Orchestrator) goalHasTickets(s *state.State, goalID string) bool {
	for _, t := range s.Tickets {
		if t.GoalID == goalID {
			return true
		}
	}
	return false
}

// allGoalsDecomposed reports whether every Goal has a ticket, except a
// cancelled one, which may never get one.
func (o *Orchestrator) allGoalsDecomposed(s *state.State) bool {
	for id, g := range s.Goals {
		if !g.Cancelled && !o.goalHasTickets(s, id) {
			return false
		}
	}
	return true
}

func sortedGoals(s *state.State) []*state.Goal {
	out := make([]*state.Goal, 0, len(s.Goals))
	for _, g := range s.Goals {
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func goalText(s *state.State, t *state.Ticket) string {
	if g := s.Goals[t.GoalID]; g != nil {
		return g.EffectiveText() // includes any mid-run amendments (GoalAmended)
	}
	return ""
}

// dependencyContext summarizes a ticket's already-merged dependencies so the
// agent can build on what they produced — the blackboard read promised by
// ADR 006, assembled deterministically from the Shared Log rather than via
// agent-to-agent messaging. For each merged dependency it lists the title, the
// worker's one-line summary, and the short merge commit. It returns "" when the
// ticket has no merged dependencies (e.g. a root ticket).
func dependencyContext(s *state.State, t *state.Ticket) string {
	var b strings.Builder
	for _, dep := range t.DependsOn {
		d := s.Tickets[dep]
		if d == nil || d.Status != state.StatusMerged {
			continue
		}
		fmt.Fprintf(&b, "- %s", d.Title)
		if d.Summary != "" && d.Summary != d.Title {
			fmt.Fprintf(&b, ": %s", d.Summary)
		}
		if d.Commit != "" {
			fmt.Fprintf(&b, " (commit %s)", shortCommit(d.Commit))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// shortCommit abbreviates a git SHA for human-readable context, leaving already
// short identifiers untouched.
func shortCommit(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// detectStalled returns claimed/running Tasks whose last activity predates the
// stall timeout. Pure function for testability (Stall Detector).
func detectStalled(s *state.State, now time.Time, timeout time.Duration) []*state.Ticket {
	var out []*state.Ticket
	for _, t := range s.Tickets {
		if t.Status != state.StatusClaimed && t.Status != state.StatusRunning {
			continue
		}
		if now.Sub(t.LastActivity) > timeout {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ShortID returns 8 hex chars of random entropy, suitable for branch suffixes and goal IDs.
func ShortID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Errorf("crypto/rand failed: %w", err))
	}
	return hex.EncodeToString(b[:])
}
