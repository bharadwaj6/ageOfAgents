package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bharadwaj6/ageOfAgents/internal/agent"
	"github.com/bharadwaj6/ageOfAgents/internal/proc"
	"github.com/bharadwaj6/ageOfAgents/internal/state"
	"github.com/bharadwaj6/ageOfAgents/internal/worktree"
	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// This file is what the Scheduler does about a failure that is not the task's
// (ADR 024): the agent hit a limit or an outage, or aoa was stopped or killed.
// The attempt is not counted, its unfinished work stays where it is, and the next
// attempt, by whichever agent can be used, carries on from it.

const (
	// agentTries is how many attempts at a task an agent may fail before the next
	// one in line takes it over: one, and one more knowing what went wrong.
	agentTries = 2
	// maxOutages is how many outages in a row an agent may have, each waited out
	// longer than the last (half an hour in all), before they count as failures
	// of the attempt. Without it, one that can never work would be tried for ever.
	maxOutages = 8
	// maxAgentDeaths is how often in a row an agent's process may be killed while
	// it works on a task before that counts as a failure of the attempt: the task
	// may well be what does it, by using up the memory for one.
	maxAgentDeaths = 2
	// maxCrashes is how often in a row aoa may die while working on a task before
	// the task is given up on: it is the likely cause, and what the lost attempts
	// spent is on no log, so no budget would end it.
	maxCrashes = 3
	// resetMargin is added to the time an agent says its limit ends at: it is
	// rounded to the minute, and asking a second early costs another hold.
	resetMargin = 30 * time.Second
	// waitLook is how often Run looks at the log while it waits for an agent.
	waitLook = 10 * time.Second
)

// UnavailableError is what Run returns when there is work left and no agent to do
// it that will be usable soon. Nothing is lost: a later Run carries on.
type UnavailableError struct {
	Until time.Time // when the first agent can be used again; zero when all are signed out
	Holds map[string]state.AgentHold
}

// Error implements error.
func (e *UnavailableError) Error() string {
	var why []string
	for name, h := range e.Holds {
		line := name + ": " + strings.TrimSpace(strings.SplitN(strings.TrimPrefix(h.Reason, "[...truncated...]\n"), "\n", 2)[0])
		if cmd := agent.CLIPresetSignIn(name); cmd != "" && h.Kind == api.InterruptSignedOut {
			line += ", sign in with `" + cmd + "`"
		}
		why = append(why, line)
	}
	slices.Sort(why)
	if e.Until.IsZero() {
		return "no agent is signed in (" + strings.Join(why, "; ") + ")"
	}
	return fmt.Sprintf("no agent can be used before %s (%s)", e.Until.Local().Format("Mon 2 Jan 15:04"), strings.Join(why, "; "))
}

// pickAgent chooses who makes the next attempt at t, or nil when nobody can now.
// The agent that has the ticket keeps it until it has failed twice, or broken
// down; then it goes to the next in line. One that cannot be used is passed over.
func (o *Orchestrator) pickAgent(s *state.State, t *state.Ticket, now time.Time) agent.Backend {
	first := max(0, slices.IndexFunc(o.agents, func(b agent.Backend) bool { return b.Name() == t.Agent }))
	if t.AgentErrored || t.AgentFailures >= agentTries {
		first++
	}
	for i := range o.agents {
		if b := o.agents[(first+i)%len(o.agents)]; s.AgentHeld(b.Name(), o.since, now) == nil {
			return b
		}
	}
	return nil
}

// awaitingAgent reports whether the ready tickets wait for nothing but an agent,
// and for when: until is zero when every one of them is signed out.
func (o *Orchestrator) awaitingAgent(s *state.State, now time.Time) (e *UnavailableError, waiting bool) {
	ready := s.ReadyTickets()
	if len(ready) == 0 || slices.ContainsFunc(ready, func(t *state.Ticket) bool { return o.pickAgent(s, t, now) != nil }) {
		return nil, false
	}
	e = &UnavailableError{Holds: map[string]state.AgentHold{}}
	for _, b := range o.agents {
		h := s.AgentHeld(b.Name(), o.since, now)
		e.Holds[b.Name()] = *h // held, or pickAgent would have chosen it
		if !h.Until.IsZero() && (e.Until.IsZero() || h.Until.Before(e.Until)) {
			e.Until = h.Until
		}
	}
	return e, true
}

// nap sleeps for d, or until ctx is done, which it notices within a second.
func (o *Orchestrator) nap(ctx context.Context, d time.Duration) {
	for ; d > 0 && ctx.Err() == nil; d -= time.Second {
		o.opt.Sleep(min(d, time.Second))
	}
}

// holdUntil decides how long an agent that said u is left alone. ok is false once
// it has been given up on. An agent that names no time is tried again after a
// wait that doubles with every hold in a row.
func (o *Orchestrator) holdUntil(name string, u *agent.Unavailable) (until time.Time, ok bool, err error) {
	if u.Kind == api.InterruptSignedOut {
		return time.Time{}, true, nil
	}
	now := o.opt.Now()
	if u.Until.After(now) {
		return u.Until.Add(resetMargin), true, nil
	}
	s, err := o.loadState()
	if err != nil {
		return time.Time{}, false, err
	}
	before := 0
	if h := s.Agents[name]; h != nil {
		if now.Before(h.Until) {
			return h.Until, true, nil // the same outage, met by another worker
		}
		before = h.Count
	}
	first, longest := 15*time.Second, 10*time.Minute
	if u.Kind == api.InterruptLimit {
		first, longest = 10*time.Minute, time.Hour
	} else if before >= maxOutages {
		return time.Time{}, false, nil
	}
	return now.Add(min(first<<min(before, 10), longest)), true, nil
}

// interrupt records that an attempt stopped part way, leaving its worktree for
// the next one.
func (o *Orchestrator) interrupt(j dispatchJob, worker string, kind api.InterruptKind, reason string, until time.Time, u usage) {
	p := api.WorkInterruptedPayload{
		TicketID: j.ticketID, Worker: worker, Agent: j.agent.Name(), Kind: kind, Reason: reason, Until: until,
		Tokens: u.tokens, Model: u.model, CostUSD: u.cost,
	}
	o.mu.Lock()
	if wt := o.worktrees[j.ticketID]; wt != nil {
		p.Worktree = wt.Path
	}
	delete(o.worktrees, j.ticketID)
	o.mu.Unlock()
	if err := o.emit(api.WorkInterrupted, p); err != nil {
		o.recordDispatchErr(fmt.Errorf("interrupt %s: %w", j.ticketID, err))
	}
}

// agentFailed handles an agent's error: an attempt that says nothing about the
// task is interrupted, any other counts as failed.
func (o *Orchestrator) agentFailed(ctx context.Context, j dispatchJob, worker string, err error, u usage) {
	var un *agent.Unavailable
	if ctx.Err() == nil && errors.As(err, &un) {
		var until time.Time
		var ok bool
		var herr error
		if un.Kind == api.InterruptKilled {
			ok = j.deaths < maxAgentDeaths // nothing is wrong with the agent: no hold on it
		} else {
			until, ok, herr = o.holdUntil(j.agent.Name(), un)
		}
		if herr != nil {
			o.recordDispatchErr(fmt.Errorf("hold %s: %w", j.agent.Name(), herr))
			return
		}
		if ok {
			o.interrupt(j, worker, un.Kind, un.Detail, until, u)
			return
		}
	}
	o.failAttempt(ctx, j, worker, failure{reason: fmt.Sprintf("agent: %v", err)}, u)
}

// workplace is where an attempt works: the worktree of the interrupted one before
// it when that is still there, else a new one cut from base. unfinished reports
// whether there is anything in it to carry on from.
func (o *Orchestrator) workplace(ctx context.Context, j dispatchJob, base string) (wt *worktree.Worktree, unfinished bool, err error) {
	if j.checkout != "" {
		if wt, err := o.repo.OpenWorktree(ctx, j.checkout); err == nil {
			_, committed, err := wt.Ahead(ctx, base)
			if err != nil {
				return nil, false, err
			}
			dirty, err := wt.Dirty(ctx)
			return wt, committed || dirty, err
		}
		// Removed since, or not in a state to work in: start over.
	}
	branch := "aoa/" + worktree.SanitizeBranch(j.ticketID) + "-" + ShortID()
	wt, err = o.repo.AddWorktreeFrom(ctx, o.worktreePath(branch), branch, base)
	return wt, false, err
}

// unfinishedBecause is how a prompt explains an interrupted attempt.
var unfinishedBecause = map[api.InterruptKind]string{
	api.InterruptLimit:     "the agent working on it reached its usage limit",
	api.InterruptSignedOut: "the agent working on it was signed out",
	api.InterruptOutage:    "the agent working on it lost its connection",
	api.InterruptKilled:    "the process of the agent working on it was killed",
	api.InterruptStopped:   "it was stopped",
	api.InterruptCrashed:   "the program running it died",
}

// recoverOrphans takes back the attempts an earlier process left running. There
// is one Scheduler, so an attempt on the log that this process is not running has
// nobody waiting for it: the aoa that was is dead. Its agent may not be. It is
// stopped first, so that two never work in one worktree.
func (o *Orchestrator) recoverOrphans() error {
	s, err := o.loadState()
	if err != nil {
		return err
	}
	for _, id := range s.TicketOrder {
		t := s.Tickets[id]
		if len(t.ActiveWorkers) == 0 || t.Status.IsTerminal() || o.inFlightFor(id) > 0 {
			continue
		}
		p := api.WorkInterruptedPayload{
			TicketID: id, Agent: t.Agent, Kind: api.InterruptCrashed, Worktree: t.Checkout,
			Reason: "the aoa process running it died",
		}
		if err := proc.StopGroup(t.AgentPID, t.AgentStarted); err != nil {
			p.Worktree, p.Reason = "", p.Reason+"; its agent could not be stopped, so its work is left alone: "+err.Error()
		}
		if t.Crashes+1 >= maxCrashes {
			if err := o.emit(api.TicketFailed, api.TicketFailedPayload{
				TicketID: id, Worker: t.ActiveWorkers[0], Worktree: t.Checkout,
				Reason: fmt.Sprintf("aoa died %d times while an agent worked on it", t.Crashes+1),
			}); err != nil {
				return err
			}
			continue
		}
		for _, w := range t.ActiveWorkers {
			p.Worker = w
			if err := o.emit(api.WorkInterrupted, p); err != nil {
				return err
			}
		}
	}
	return nil
}
