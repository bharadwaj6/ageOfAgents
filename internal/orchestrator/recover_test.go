package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bharadwaj6/ageOfAgents/internal/agent"
	"github.com/bharadwaj6/ageOfAgents/internal/proc"
	"github.com/bharadwaj6/ageOfAgents/internal/state"
	"github.com/bharadwaj6/ageOfAgents/internal/verify"
	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// fakeAgent is a Backend whose attempts do what do says. n counts its attempts
// from 1.
type fakeAgent struct {
	name string
	do   func(ctx context.Context, n int, task agent.Task) (agent.Result, error)

	mu    sync.Mutex
	tasks []agent.Task
}

func (a *fakeAgent) Name() string { return a.name }

func (a *fakeAgent) Run(ctx context.Context, task agent.Task) (agent.Result, error) {
	a.mu.Lock()
	a.tasks = append(a.tasks, task)
	n := len(a.tasks)
	a.mu.Unlock()
	return a.do(ctx, n, task)
}

func (a *fakeAgent) attempts() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.tasks)
}

// writes makes an agent that writes file in its worktree and succeeds.
func writes(name, file string) *fakeAgent {
	return &fakeAgent{name: name, do: func(_ context.Context, _ int, task agent.Task) (agent.Result, error) {
		return agent.Result{}, put(task, file)
	}}
}

func put(task agent.Task, file string) error {
	return os.WriteFile(filepath.Join(task.Worktree, file), []byte("x\n"), 0o644)
}

// half leaves half the work behind and ends the attempt with err. Agents run off
// the test's goroutine, so they return what goes wrong instead of failing the test.
func half(task agent.Task, err error) error {
	if werr := put(task, "half.txt"); werr != nil {
		return werr
	}
	return err
}

func unavailable(kind api.InterruptKind, until time.Time) error {
	return fmt.Errorf("fake: %w", &agent.Unavailable{Kind: kind, Until: until, Detail: "says no"})
}

// fakeClock is a clock that only sleeping moves.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Now()} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// on makes a run use the clock. Run also sleeps between its looks at a busy
// worker, and how many looks fit in depends on the machine, so a look moves the
// clock by next to nothing: what the tests measure is the waiting.
func (c *fakeClock) on(opt Options) Options {
	opt.Now, opt.Sleep, opt.PollInterval = c.Now, c.Sleep, time.Nanosecond
	return opt
}

// ofType lists the log's events of one type.
func (h *harness) ofType(t *testing.T, typ api.EventType) []api.Event {
	t.Helper()
	events, err := h.led.Read()
	require.NoError(t, err)
	var out []api.Event
	for _, e := range events {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func gateOf(script string) verify.Verifier {
	return verify.Verifier{Commands: []verify.Command{{"sh", "-c", script}}}
}

// The point of it all: an agent runs into its limit half way, and the next one
// finishes what it began, in the same directory, at no cost to the task.
func TestAnotherAgentCarriesOnAtALimit(t *testing.T) {
	first := &fakeAgent{name: "a", do: func(_ context.Context, _ int, task agent.Task) (agent.Result, error) {
		return agent.Result{Tokens: 70, CostUSD: 0.5}, half(task, unavailable(api.InterruptLimit, time.Now().Add(3*time.Hour)))
	}}
	second := writes("b", "rest.txt")
	o, h := setup(t, first, gateOf("test -f half.txt && test -f rest.txt || ! test -f rest.txt"),
		Options{Concurrency: 1, MaxAttempts: 1, Fallbacks: []agent.Backend{second}})
	h.submitGoal(t, "g1", "do it")
	h.submitGoal(t, "g2", "and this")
	require.NoError(t, o.Run(context.Background()))

	s := h.state(t)
	tk := s.Tickets["g1-impl"]
	require.Equal(t, state.StatusMerged, tk.Status)
	require.Equal(t, 1, tk.Attempts, "the interrupted attempt does not count")
	require.Equal(t, "b", tk.Agent)
	require.Equal(t, 70, tk.TokensSpent, "but what it spent does")
	require.InDelta(t, 0.5, tk.CostUSD(nil), 1e-9)
	require.FileExists(t, filepath.Join(h.repo.Dir, "half.txt"))
	require.FileExists(t, filepath.Join(h.repo.Dir, "rest.txt"))

	require.Equal(t, first.tasks[0].Worktree, second.tasks[0].Worktree)
	require.Contains(t, second.tasks[0].Unfinished, "usage limit")
	require.Equal(t, 1, second.tasks[0].Attempt)
	require.Equal(t, 1, first.attempts(), "an agent at its limit is not asked again for the next task")
	require.Empty(t, second.tasks[1].Unfinished)
	require.NoDirExists(t, first.tasks[0].Worktree, "the worktree goes when its work has merged")
}

// With nobody to take over, the run waits for the time the agent gave, says so
// once, and then the same agent carries on.
func TestTheRunWaitsForALimitToEnd(t *testing.T) {
	clock := newFakeClock()
	back := clock.Now().Add(3 * time.Hour)
	var asked time.Time
	a := &fakeAgent{name: "a"}
	a.do = func(_ context.Context, n int, task agent.Task) (agent.Result, error) {
		if n == 1 {
			return agent.Result{}, unavailable(api.InterruptLimit, back)
		}
		asked = clock.Now()
		return agent.Result{}, put(task, "done.txt")
	}
	var waits []*UnavailableError
	o, h := setup(t, a, gateOf("true"), clock.on(Options{
		Concurrency: 1, MaxAttempts: 1,
		OnWait: func(e *UnavailableError) { waits = append(waits, e) },
	}))
	h.submitGoal(t, "g1", "do it")
	require.NoError(t, o.Run(context.Background()))

	require.Equal(t, state.StatusMerged, h.state(t).Tickets["g1-impl"].Status)
	require.False(t, asked.Before(back.Add(resetMargin)), "not asked before its limit ended")
	require.WithinDuration(t, back.Add(resetMargin), asked, time.Minute)
	require.Len(t, waits, 1)
	require.True(t, waits[0].Until.Equal(back.Add(resetMargin)))
	require.Empty(t, a.tasks[1].Unfinished, "it had left nothing to carry on from")
}

// A limit that ends in days ends the run, with nothing lost: the next one, once
// the agent is back, finishes the task.
func TestALongLimitEndsTheRunUntilLater(t *testing.T) {
	clock := newFakeClock()
	a := &fakeAgent{name: "a"}
	a.do = func(_ context.Context, n int, task agent.Task) (agent.Result, error) {
		if n == 1 {
			return agent.Result{}, half(task, unavailable(api.InterruptLimit, clock.Now().Add(60*time.Hour)))
		}
		return agent.Result{}, put(task, "rest.txt")
	}
	o, h := setup(t, a, gateOf("true"), clock.on(Options{Concurrency: 1, MaxAttempts: 1}))
	h.submitGoal(t, "g1", "do it")
	begin := clock.Now()
	var gone *UnavailableError
	require.ErrorAs(t, o.Run(context.Background()), &gone)
	require.ErrorContains(t, gone, "a: says no")
	require.ErrorAs(t, o.Run(context.Background()), &gone, "still held in the next run")
	require.Equal(t, 1, a.attempts())
	require.WithinDuration(t, begin, clock.Now(), time.Minute, "it did not sit there")

	clock.Sleep(61 * time.Hour)
	require.NoError(t, o.Run(context.Background()))
	require.FileExists(t, filepath.Join(h.repo.Dir, "half.txt"))
	require.FileExists(t, filepath.Join(h.repo.Dir, "rest.txt"))
}

// A signed-out agent is not asked again until aoa is started again, by when
// somebody may have signed in.
func TestASignedOutAgentIsAskedAgainByTheNextRun(t *testing.T) {
	a := &fakeAgent{name: "claudecode"}
	a.do = func(_ context.Context, n int, task agent.Task) (agent.Result, error) {
		if n == 1 {
			return agent.Result{}, unavailable(api.InterruptSignedOut, time.Time{})
		}
		return agent.Result{}, put(task, "done.txt")
	}
	o, h := setup(t, a, gateOf("true"), Options{Concurrency: 1, MaxAttempts: 1})
	h.submitGoal(t, "g1", "one")
	h.submitGoal(t, "g2", "two")
	require.ErrorContains(t, o.Run(context.Background()), "sign in with `claude auth login`")
	require.Equal(t, 1, a.attempts())
	require.NoError(t, o.Run(context.Background()))
	require.Empty(t, h.state(t).Agents, "it works again")
}

// An agent whose process is killed costs the task nothing: the same one goes on
// at once in the same directory. When it happens every time, the task may be the
// reason, so it counts, and the next agent gets its turn.
func TestAKilledAgentCarriesOn(t *testing.T) {
	a := &fakeAgent{name: "a", do: func(_ context.Context, n int, task agent.Task) (agent.Result, error) {
		if n == 1 {
			return agent.Result{}, half(task, unavailable(api.InterruptKilled, time.Time{}))
		}
		return agent.Result{}, put(task, "rest.txt")
	}}
	o, h := setup(t, a, gateOf("true"), Options{Concurrency: 1, MaxAttempts: 1, Fallbacks: []agent.Backend{writes("b", "b.txt")}})
	h.submitGoal(t, "g1", "do it")
	require.NoError(t, o.Run(context.Background()))
	tk := h.state(t).Tickets["g1-impl"]
	require.Equal(t, state.StatusMerged, tk.Status)
	require.Equal(t, 1, tk.Attempts)
	require.Equal(t, "a", tk.Agent)
	require.Equal(t, a.tasks[0].Worktree, a.tasks[1].Worktree)
	require.Contains(t, a.tasks[1].Unfinished, "was killed")
	require.FileExists(t, filepath.Join(h.repo.Dir, "half.txt"))
	require.Empty(t, h.state(t).Agents, "nothing is wrong with the agent, so there is no hold on it")
}

// An agent that changes nothing usually says why. It is on the log for the next
// attempt and for the user.
func TestAnAgentThatChangesNothingIsQuoted(t *testing.T) {
	a := &fakeAgent{name: "a", do: func(context.Context, int, agent.Task) (agent.Result, error) {
		return agent.Result{Trace: strings.Repeat("Looking. ", 200) + "It is there already."}, nil
	}}
	o, h := setup(t, a, gateOf("true"), Options{Concurrency: 1, MaxAttempts: 2})
	h.submitGoal(t, "g1", "do it")
	require.NoError(t, o.Run(context.Background()))
	tk := h.state(t).Tickets["g1-impl"]
	require.Equal(t, state.StatusFailed, tk.Status)
	require.True(t, strings.HasPrefix(tk.LastFailReason, "agent produced no changes\nIt said: …"), tk.LastFailReason)
	require.True(t, strings.HasSuffix(tk.LastFailReason, "It is there already."), tk.LastFailReason)
	require.Less(t, len(tk.LastFailReason), 700)
	require.Contains(t, a.tasks[1].LastFailure, "It is there already.")
}

func TestAnAgentKilledEveryTimeIsReplaced(t *testing.T) {
	dies := func(name string) *fakeAgent {
		return &fakeAgent{name: name, do: func(_ context.Context, _ int, task agent.Task) (agent.Result, error) {
			return agent.Result{}, half(task, unavailable(api.InterruptKilled, time.Time{}))
		}}
	}
	a, b := dies("a"), dies("b")
	o, h := setup(t, a, gateOf("true"), Options{Concurrency: 1, MaxAttempts: 2, Fallbacks: []agent.Backend{b}})
	h.submitGoal(t, "g1", "do it")
	require.NoError(t, o.Run(context.Background()))
	require.Equal(t, state.StatusFailed, h.state(t).Tickets["g1-impl"].Status)
	require.Equal(t, maxAgentDeaths+1, a.attempts())
	require.Equal(t, maxAgentDeaths+1, b.attempts(), "the next agent starts with a clean slate")
	require.True(t, b.tasks[0].NoResult, "it is told that there was nothing to verify")
	require.Contains(t, b.tasks[0].LastFailure, "says no")
}

// An outage is waited out for longer and longer, and one that never ends is a
// failure in the end.
func TestAnOutageIsRetriedAndThenGivenUpOn(t *testing.T) {
	clock := newFakeClock()
	var at []time.Time
	a := &fakeAgent{name: "a", do: func(context.Context, int, agent.Task) (agent.Result, error) {
		at = append(at, clock.Now())
		return agent.Result{}, unavailable(api.InterruptOutage, time.Time{})
	}}
	o, h := setup(t, a, gateOf("true"), clock.on(Options{Concurrency: 1, MaxAttempts: 1}))
	h.submitGoal(t, "g1", "do it")
	require.NoError(t, o.Run(context.Background()))
	tk := h.state(t).Tickets["g1-impl"]
	require.Equal(t, state.StatusFailed, tk.Status)
	require.Contains(t, tk.LastFailReason, "says no")
	require.Len(t, at, maxOutages+1)
	require.Greater(t, at[len(at)-1].Sub(at[0]), 25*time.Minute, "a short outage never costs a task")
}

// How long an agent is left alone, by what it said and how often in a row.
func TestHoldUntil(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, c := range []struct {
		kind api.InterruptKind
		said time.Duration // when it said it would be back; 0 for not said
		want []time.Duration
		ends bool // given up on after those
	}{
		{api.InterruptOutage, 0, []time.Duration{15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 10 * time.Minute, 10 * time.Minute}, true},
		{api.InterruptLimit, 0, []time.Duration{10 * time.Minute, 20 * time.Minute, 40 * time.Minute, time.Hour, time.Hour}, false},
		{api.InterruptLimit, 5 * time.Hour, []time.Duration{5*time.Hour + resetMargin, 5*time.Hour + resetMargin}, false},
		{api.InterruptLimit, -time.Minute, []time.Duration{10 * time.Minute}, false}, // a time already past says nothing
	} {
		at := now
		o, h := setup(t, writes("a", "f"), gateOf("true"), Options{Now: func() time.Time { return at }})
		u := &agent.Unavailable{Kind: c.kind}
		for i, want := range c.want {
			if c.said != 0 {
				u.Until = at.Add(c.said)
			}
			until, ok, err := o.holdUntil("a", u)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, want, until.Sub(at), "%s, hold %d", c.kind, i+1)
			h.appendAt(t, at, api.WorkInterrupted, api.WorkInterruptedPayload{TicketID: "t", Agent: "a", Kind: c.kind, Until: until})
			at = until
		}
		_, ok, err := o.holdUntil("a", u)
		require.NoError(t, err)
		require.Equal(t, !c.ends, ok)
	}
}

// Several workers meeting one outage are one outage.
func TestOneOutageMetByManyWorkersIsCountedOnce(t *testing.T) {
	clock := newFakeClock()
	var met sync.WaitGroup
	met.Add(4)
	a := &fakeAgent{name: "a"}
	a.do = func(_ context.Context, n int, task agent.Task) (agent.Result, error) {
		if n <= 4 {
			met.Done()
			met.Wait()
			return agent.Result{}, unavailable(api.InterruptOutage, time.Time{})
		}
		return agent.Result{}, put(task, task.TicketID)
	}
	o, h := setup(t, a, gateOf("true"), clock.on(Options{Concurrency: 4, MaxAttempts: 1}))
	for _, g := range []string{"g1", "g2", "g3", "g4"} {
		h.submitGoal(t, g, g)
	}
	require.NoError(t, o.Run(context.Background()))
	require.Empty(t, h.ofType(t, api.TicketFailed))
	s := state.New()
	events, err := h.led.Read()
	require.NoError(t, err)
	interruptions := 0
	for _, e := range events {
		require.NoError(t, s.Apply(e))
		if e.Type == api.WorkInterrupted {
			interruptions++
			require.Equal(t, 1, s.Agents["a"].Count)
		}
	}
	require.Equal(t, 4, interruptions)
}

// Who works on a task: the agent that has it gets a second try knowing what went
// wrong, then the next in line does. One that breaks down hands over at once.
func TestWhoMakesTheNextAttempt(t *testing.T) {
	bad := func(name string) *fakeAgent { return writes(name, "bad.txt") }
	broken := func(name string) *fakeAgent {
		return &fakeAgent{name: name, do: func(context.Context, int, agent.Task) (agent.Result, error) {
			return agent.Result{}, errors.New("panic")
		}}
	}
	for name, c := range map[string]struct {
		agents   []*fakeAgent
		attempts int
		want     string
		status   state.TicketStatus
	}{
		"rejected twice":         {[]*fakeAgent{bad("a"), writes("b", "good.txt")}, 3, "a a b", state.StatusMerged},
		"broken":                 {[]*fakeAgent{broken("a"), writes("b", "good.txt")}, 2, "a b", state.StatusMerged},
		"round to the first":     {[]*fakeAgent{broken("a"), broken("b")}, 3, "a b a", state.StatusFailed},
		"only one, as ever":      {[]*fakeAgent{bad("a")}, 3, "a a a", state.StatusFailed},
		"attempts run out first": {[]*fakeAgent{bad("a"), writes("b", "good.txt")}, 2, "a a", state.StatusFailed},
	} {
		t.Run(name, func(t *testing.T) {
			var rest []agent.Backend
			for _, a := range c.agents[1:] {
				rest = append(rest, a)
			}
			o, h := setup(t, c.agents[0], gateOf("test ! -f bad.txt"),
				Options{Concurrency: 1, MaxAttempts: c.attempts, CrashLoopThreshold: 9, Fallbacks: rest})
			h.submitGoal(t, "g1", "do it")
			require.NoError(t, o.Run(context.Background()))
			var who []string
			for _, e := range h.ofType(t, api.WorkStarted) {
				var p api.WorkStartedPayload
				require.NoError(t, e.DecodePayload(&p))
				who = append(who, p.Agent)
			}
			require.Equal(t, c.want, strings.Join(who, " "))
			require.Equal(t, c.status, h.state(t).Tickets["g1-impl"].Status)
		})
	}
}

// Stopping aoa costs nothing: the attempt is not counted and its work is there
// for the next run.
func TestAStoppedAttemptIsCarriedOn(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	a := &fakeAgent{name: "a"}
	a.do = func(ctx context.Context, n int, task agent.Task) (agent.Result, error) {
		if n == 1 {
			stop()
			<-ctx.Done()
			return agent.Result{Tokens: 5}, half(task, errors.New("signal: terminated"))
		}
		return agent.Result{}, put(task, "rest.txt")
	}
	o, h := setup(t, a, gateOf("true"), Options{Concurrency: 1, MaxAttempts: 1})
	h.submitGoal(t, "g1", "do it")
	require.ErrorIs(t, o.Run(ctx), context.Canceled)

	tk := h.state(t).Tickets["g1-impl"]
	require.Equal(t, state.StatusReady, tk.Status)
	require.Equal(t, 0, tk.Attempts)
	require.Equal(t, 5, tk.TokensSpent)
	require.Empty(t, h.state(t).Agents, "nothing is wrong with the agent")

	require.NoError(t, o.Run(context.Background()))
	require.Contains(t, a.tasks[1].Unfinished, "stopped")
	require.FileExists(t, filepath.Join(h.repo.Dir, "half.txt"))
	require.Equal(t, 1, h.state(t).Tickets["g1-impl"].Attempts)
}

// Stopping aoa while a change is being tested neither fails the change nor
// leaves it, untested, on the branch.
func TestStoppingDuringTheGateJudgesNothing(t *testing.T) {
	gate, running, release := parkingGate(t, true)
	o, h := setup(t, writes("a", "done.txt"), gate, Options{Concurrency: 1, MaxAttempts: 1})
	h.submitGoal(t, "g1", "do it")
	before, err := h.repo.Head(context.Background())
	require.NoError(t, err)

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- o.Run(ctx) }()
	waitFor(t, "the Gate to start", func() bool { _, err := os.Stat(running); return err == nil })
	stop()
	require.ErrorIs(t, <-done, context.Canceled)

	head, err := h.repo.Head(context.Background())
	require.NoError(t, err)
	require.Equal(t, before, head)
	tk := h.state(t).Tickets["g1-impl"]
	require.Equal(t, state.StatusProposed, tk.Status)
	require.Equal(t, 1, tk.Attempts)

	require.NoError(t, os.WriteFile(release, nil, 0o644))
	require.NoError(t, o.Run(context.Background()))
	require.Equal(t, state.StatusMerged, h.state(t).Tickets["g1-impl"].Status)
	require.Len(t, h.ofType(t, api.WorkStarted), 1, "the change was finished: no agent is paid again")
}

// orphan puts on the log an attempt whose aoa is dead, in a worktree holding
// half its work, with pid still running.
func (h *harness) orphan(t *testing.T, pid int) (checkout string) {
	t.Helper()
	h.submitGoal(t, "g1", "do it")
	h.readyTicket(t, "g1", "g1-impl", "Implement: do it")
	wt, err := h.repo.AddWorktree(context.Background(), filepath.Join(h.base, "wt", "old"), "aoa/old")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(wt.Path, "half.txt"), []byte("x\n"), 0o644))
	h.died(t, wt.Path, pid)
	return wt.Path
}

// died logs one more attempt that was cut off.
func (h *harness) died(t *testing.T, checkout string, pid int) {
	t.Helper()
	h.appendAt(t, time.Now(), api.TicketClaimed, api.TicketClaimedPayload{TicketID: "g1-impl", Worker: "w"})
	h.appendAt(t, time.Now(), api.WorkStarted, api.WorkStartedPayload{TicketID: "g1-impl", Worker: "w", Worktree: checkout, Agent: "a"})
	h.appendAt(t, time.Now(), api.Heartbeat, api.HeartbeatPayload{TicketID: "g1-impl", Worker: "w", PID: pid, Started: proc.Started(pid)})
}

// aoa was killed and its agent was not. The next run stops the agent, then
// carries on in its worktree, at once and without counting the attempt.
func TestACrashedRunIsPickedUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("leftover processes are not looked for on Windows")
	}
	left := exec.Command("sh", "-c", "sleep 60 & wait")
	proc.Lead(left)
	require.NoError(t, left.Start())
	gone := make(chan error, 1)
	go func() { gone <- left.Wait() }()

	oldAgent := "not asked"
	a := &fakeAgent{name: "a"}
	a.do = func(_ context.Context, _ int, task agent.Task) (agent.Result, error) {
		oldAgent = proc.Started(left.Process.Pid)
		return agent.Result{}, put(task, "rest.txt")
	}
	o, h := setup(t, a, gateOf("true"), Options{Concurrency: 1, MaxAttempts: 1})
	checkout := h.orphan(t, left.Process.Pid)
	require.NoError(t, os.WriteFile(filepath.Join(gitDirOf(checkout), "index.lock"), nil, 0o644)) // it died inside git

	require.NoError(t, o.Run(context.Background()))
	<-gone
	require.Empty(t, oldAgent, "the old agent was gone before the new one started")
	tk := h.state(t).Tickets["g1-impl"]
	require.Equal(t, state.StatusMerged, tk.Status)
	require.Equal(t, 1, tk.Attempts)
	require.Equal(t, 0, tk.Crashes)
	require.Contains(t, a.tasks[0].Unfinished, "died")
	require.FileExists(t, filepath.Join(h.repo.Dir, "half.txt"))
}

// gitDirOf is the git directory of a worktree.
func gitDirOf(checkout string) string {
	out, err := exec.Command("git", "-C", checkout, "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		return err.Error()
	}
	return strings.TrimSpace(string(out))
}

// The kept worktree is somebody's to delete, so the next attempt can start over.
func TestACrashedRunWhoseWorktreeIsGoneStartsOver(t *testing.T) {
	a := writes("a", "rest.txt")
	o, h := setup(t, a, gateOf("true"), Options{Concurrency: 1, MaxAttempts: 1})
	require.NoError(t, os.RemoveAll(h.orphan(t, 0)))
	require.NoError(t, o.Run(context.Background()))
	require.Empty(t, a.tasks[0].Unfinished)
	require.Equal(t, state.StatusMerged, h.state(t).Tickets["g1-impl"].Status)
}

// A task that takes aoa down with it every time is given up on.
func TestATaskThatKeepsKillingAoaFails(t *testing.T) {
	a := writes("a", "rest.txt")
	o, h := setup(t, a, gateOf("true"), Options{Concurrency: 1, MaxAttempts: 1})
	checkout := h.orphan(t, 0)
	for range maxCrashes - 1 {
		require.NoError(t, o.recoverOrphans())
		require.Equal(t, state.StatusReady, h.state(t).Tickets["g1-impl"].Status)
		h.died(t, checkout, 0)
	}
	require.NoError(t, o.Run(context.Background()))
	tk := h.state(t).Tickets["g1-impl"]
	require.Equal(t, state.StatusFailed, tk.Status)
	require.Equal(t, checkout, tk.Worktree, "its work is there to look at")
	require.Zero(t, a.attempts())
}

// An agent that commits its work has done its work.
func TestWorkTheAgentCommittedItselfIsProposed(t *testing.T) {
	a := &fakeAgent{name: "a", do: func(_ context.Context, _ int, task agent.Task) (agent.Result, error) {
		if err := put(task, "done.txt"); err != nil {
			return agent.Result{}, err
		}
		out, err := exec.Command("sh", "-c", `cd "$0" && git add -A && git -c user.name=t -c user.email=t@example.com -c commit.gpgsign=false commit -qm mine`, task.Worktree).CombinedOutput()
		if err != nil {
			return agent.Result{}, fmt.Errorf("%w: %s", err, out)
		}
		return agent.Result{}, nil
	}}
	o, h := setup(t, a, gateOf("true"), Options{Concurrency: 1, MaxAttempts: 1})
	h.submitGoal(t, "g1", "do it")
	require.NoError(t, o.Run(context.Background()))
	require.FileExists(t, filepath.Join(h.repo.Dir, "done.txt"))
}

// Work nobody will carry on with is not left lying around.
func TestCancellingDropsUnfinishedWork(t *testing.T) {
	a := &fakeAgent{name: "a", do: func(_ context.Context, _ int, task agent.Task) (agent.Result, error) {
		return agent.Result{}, half(task, unavailable(api.InterruptLimit, time.Now().Add(60*time.Hour)))
	}}
	o, h := setup(t, a, gateOf("true"), Options{Concurrency: 1, MaxAttempts: 1})
	h.submitGoal(t, "g1", "do it")
	var gone *UnavailableError
	require.ErrorAs(t, o.Run(context.Background()), &gone)
	require.DirExists(t, a.tasks[0].Worktree)
	h.appendAt(t, time.Now(), api.GoalCancelled, api.GoalCancelledPayload{GoalID: "g1"})
	require.NoError(t, o.Run(context.Background()))
	require.NoDirExists(t, a.tasks[0].Worktree)
}
