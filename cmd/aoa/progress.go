package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/bharadwaj6/ageOfAgents/internal/agent"
	"github.com/bharadwaj6/ageOfAgents/internal/config"
	"github.com/bharadwaj6/ageOfAgents/internal/orchestrator"
	"github.com/bharadwaj6/ageOfAgents/internal/state"
	"github.com/bharadwaj6/ageOfAgents/internal/worktree"
	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// titleMax bounds a task's title on one line of output.
const titleMax = 72

// progress prints what happens in a run as its events are appended: one line
// per thing worth knowing, and on a terminal a last line that keeps count. It
// only reads the Event Log's events, so what it shows is what was recorded.
type progress struct {
	out     io.Writer
	live    bool // out is a terminal: redraw the counting line, use colour
	begin   time.Time
	pricing map[string]float64
	s       *state.State
	started map[string]time.Time // when each task's first attempt began
	named   map[string]bool      // tasks whose title has been printed
	spent0  float64              // what the run had cost before this process
	news    chan news
	done    chan struct{}
}

// news is one thing to show: an event, or a line that no event stands for.
type news struct {
	event api.Event
	line  string
}

// newProgress starts printing to out. before is what the log already holds, for
// a run that is carried on with.
func newProgress(out io.Writer, before []api.Event, pricing map[string]float64) *progress {
	p := &progress{
		out: out, live: isTerminal(out), begin: time.Now(), pricing: pricing,
		s: state.New(), started: map[string]time.Time{}, named: map[string]bool{},
		// Sized so that a slow terminal never holds up the Event Log's lock.
		news: make(chan news, 4096), done: make(chan struct{}),
	}
	for _, e := range before {
		p.apply(e)
	}
	clear(p.named) // by the process before this one
	p.spent0 = p.s.Spend.CostUSD(pricing)
	go p.loop()
	return p
}

// observe is the ledger's append hook.
func (p *progress) observe(e api.Event) { p.news <- news{event: e} }

// waiting is told when the Scheduler starts to wait for an agent.
func (p *progress) waiting(e *orchestrator.UnavailableError) {
	p.news <- news{line: p.paint("33", "  ⏸ ") + waitLine(e) + " (Ctrl-C stops; `aoa do --resume` carries on later)"}
}

// close prints what is still queued and stops.
func (p *progress) close() {
	close(p.news)
	<-p.done
}

func (p *progress) loop() {
	defer close(p.done)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case n, ok := <-p.news:
			if !ok {
				p.erase()
				return
			}
			line := n.line
			if line == "" {
				line = p.apply(n.event)
			}
			if line != "" {
				p.erase()
				fmt.Fprintln(p.out, line)
				p.count()
			}
		case <-tick.C:
			p.erase()
			p.count()
		}
	}
}

// erase wipes the counting line, and count draws it again.
func (p *progress) erase() {
	if p.live {
		fmt.Fprintf(p.out, "\r\033[K")
	}
}

func (p *progress) count() {
	if !p.live {
		return
	}
	var working, checking, landed, total int
	for _, t := range p.s.Tickets {
		if t.Status == state.StatusDecomposed {
			continue
		}
		total++
		switch t.Status {
		case state.StatusClaimed, state.StatusRunning:
			working++
		case state.StatusProposed:
			checking++
		case state.StatusMerged:
			landed++
		}
	}
	line := fmt.Sprintf("    %d of %d landed", landed, total)
	if working > 0 {
		line += fmt.Sprintf(" · %d working", working)
	}
	if checking > 0 {
		line += fmt.Sprintf(" · %d being checked", checking)
	}
	line += " · " + clock(time.Since(p.begin))
	if usd := p.s.Spend.CostUSD(p.pricing); usd > 0 {
		line += fmt.Sprintf(" · $%.2f", usd)
	}
	fmt.Fprintf(p.out, "%s", p.paint("2", line))
}

// apply folds an event into the run's state and returns the line that tells a
// person about it, or "" when there is nothing to tell.
func (p *progress) apply(e api.Event) string {
	var id struct {
		TicketID string `json:"ticket_id"`
		Reason   string `json:"reason"`
	}
	if len(e.Payload) > 0 && e.DecodePayload(&id) != nil {
		return ""
	}
	before := ""
	if t := p.s.Tickets[id.TicketID]; t != nil {
		before = t.Agent
	}
	if err := p.s.Apply(e); err != nil {
		return ""
	}
	t := p.s.Tickets[id.TicketID]
	if t == nil {
		if e.Type == api.BudgetExhausted || e.Type == api.GoalBudgetExceeded {
			return p.paint("33", "  ! ") + "spending limit reached: nothing new starts, work in progress finishes"
		}
		return ""
	}
	n := taskLabel(t)
	switch e.Type {
	case api.WorkStarted:
		var w api.WorkStartedPayload
		if e.DecodePayload(&w) != nil {
			return ""
		}
		if _, again := p.started[t.ID]; !again {
			p.started[t.ID] = e.Timestamp
		}
		// What is new about this attempt: the task, who does it, or that it goes on
		// with work already begun. A plain retry has just been announced as one.
		var parts []string
		if !p.named[t.ID] {
			p.named[t.ID] = true
			parts = append(parts, shortTitle(t.Title))
		}
		who := agentList([]string{w.Agent}, "")
		switch taken := before != "" && before != w.Agent; {
		case taken && w.Resumed:
			parts = append(parts, who+" carries on with the unfinished work")
		case taken:
			parts = append(parts, who+" takes over")
		case w.Resumed:
			parts = append(parts, "carrying on with the unfinished work")
		}
		if len(parts) == 0 {
			return ""
		}
		return p.paint("36", "  ▸ ") + n + " " + strings.Join(parts, " — ")
	case api.WorkInterrupted:
		var w api.WorkInterruptedPayload
		if e.DecodePayload(&w) != nil || w.Kind == api.InterruptStopped {
			return "" // the user stopped it, and knows
		}
		if w.Kind == api.InterruptCrashed {
			return p.paint("33", "  ↻ ") + n + " was cut off when aoa last died"
		}
		if w.Kind == api.InterruptKilled {
			return p.paint("33", "  ↻ ") + n + " " + agentList([]string{w.Agent}, "") + " was killed"
		}
		return p.paint("33", "  ⏸ ") + n + " " + holdLine(w.Agent, w.Kind, w.Until, w.Reason)
	case api.WorkerRestarted, api.VerificationFailed:
		return p.paint("33", "  ↻ ") + n + " " + plainReason(id.Reason) + " — trying again"
	case api.TicketDecomposed:
		return p.paint("36", "  ⑂ ") + n + " split into " + plural(len(t.Children), "smaller task")
	case api.TicketFailed:
		return p.paint("31", "  ✗ ") + n + " " + plainReason(id.Reason)
	case api.Merged:
		line := p.paint("32", "  ✓ ") + n + " landed"
		if t.Unchecked {
			line += ", unchecked"
		}
		if at, ok := p.started[t.ID]; ok {
			line += " in " + clock(e.Timestamp.Sub(at))
		}
		if usd := t.CostUSD(p.pricing); usd > 0 {
			line += fmt.Sprintf(" ($%.2f)", usd)
		}
		return line
	}
	return ""
}

// paint wraps s in an ANSI colour when out is a terminal that wants one.
func (p *progress) paint(code, s string) string {
	if !p.live || os.Getenv("NO_COLOR") != "" {
		return s
	}
	return "\033[" + code + "m" + s + "\033[0m"
}

// taskLabel is the short number a run's task goes by: "2", or "2/api" for a
// piece of it.
func taskLabel(t *state.Ticket) string {
	return strings.TrimPrefix(strings.TrimPrefix(t.ID, t.GoalID), "/")
}

// shortTitle is a task's first line, cut to fit one line of output.
func shortTitle(title string) string {
	first := strings.TrimSpace(strings.SplitN(strings.TrimSpace(title), "\n", 2)[0])
	if r := []rune(first); len(r) > titleMax {
		return strings.TrimSpace(string(r[:titleMax-1])) + "…"
	}
	return first
}

// plainReason is the first line of a recorded reason, in the words a person
// using `aoa do` has seen.
func plainReason(reason string) string {
	reason = strings.TrimSpace(strings.SplitN(strings.TrimSpace(reason), "\n", 2)[0])
	switch {
	case reason == "":
		return "stopped"
	case strings.HasPrefix(reason, "verification failed: "):
		return "check failed: " + asTyped(strings.TrimPrefix(reason, "verification failed: "))
	case strings.HasPrefix(reason, "merge failed: "):
		return "conflicts with a task that landed first"
	case strings.HasPrefix(reason, "agent: "):
		return "agent failed: " + strings.TrimPrefix(reason, "agent: ")
	}
	return reason
}

// clock renders a duration the way people read one: 8s, 3m04s, 1h02m.
func clock(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// holdLine says in one line that an agent cannot be used, why, and until when.
func holdLine(name string, kind api.InterruptKind, until time.Time, reason string) string {
	line := agentList([]string{name}, "")
	switch kind {
	case api.InterruptLimit:
		line += " reached its usage limit"
	case api.InterruptSignedOut:
		line += " is not signed in"
		if cmd := agent.CLIPresetSignIn(name); cmd != "" {
			line += " (run `" + cmd + "`)"
		}
	default:
		line += " could not reach its model: " + shortTitle(reason)
	}
	if !until.IsZero() {
		line += ", next try " + when(until)
	}
	return line
}

// waitLine says that no agent can be used, and when the first is tried again.
func waitLine(e *orchestrator.UnavailableError) string {
	names := slices.Sorted(maps.Keys(e.Holds))
	return "waiting for " + agentList(names, " or ") + ", next try " + when(e.Until)
}

// when says a moment to come the way it is of use: how long until then when that
// is minutes, and the time of day when it is longer.
func when(t time.Time) string {
	if d := time.Until(t); d < 10*time.Minute {
		return "in " + clock(max(d, 0))
	}
	return "at " + clockTime(t)
}

// clockTime is a time of day, with its date unless that is today.
func clockTime(t time.Time) string {
	t = t.Local()
	if t.Format(time.DateOnly) == time.Now().Format(time.DateOnly) {
		return t.Format("15:04")
	}
	return t.Format("Mon 2 Jan 15:04")
}

// isTerminal reports whether w is a terminal rather than a file or a pipe.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || os.Getenv("TERM") == "dumb" {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// agentLabels are the names people know the harnesses by.
var agentLabels = map[string]string{"claudecode": "Claude Code", "codex": "Codex"}

// agentList names harnesses for a person.
func agentList(names []string, sep string) string {
	out := make([]string, len(names))
	for i, n := range names {
		if out[i] = agentLabels[n]; out[i] == "" {
			out[i] = n
		}
	}
	return strings.Join(out, sep)
}

// agentLine says which agent a run uses, and which stand by for it.
func agentLine(cfg config.Config) string {
	line := agentList([]string{cfg.Backend}, "")
	if len(cfg.FallbackBackends) > 0 {
		line += ", with " + agentList(cfg.FallbackBackends, ", then ") + " to take over if it fails or hits a limit"
	}
	return line
}

// baseLine names the commit a run starts from, and says so when the checkout
// holds work the agents will not see.
func baseLine(ctx context.Context, repo *worktree.Repo, base string) string {
	line := base[:min(len(base), 7)]
	if subject, err := repo.Subject(ctx, base); err == nil && subject != "" {
		line += " " + shortTitle(subject)
	}
	if dirty, err := repo.Dirty(ctx); err == nil && dirty {
		line += "\n     (your uncommitted changes are not included; commit them first if the tasks need them)"
	}
	return line
}

// landedTasks counts a run's tasks and those on its branch. A task that was
// split counts through its pieces.
func landedTasks(g api.GoalView) (landed, total int) {
	for _, t := range g.Tickets {
		switch state.TicketStatus(t.Status) {
		case state.StatusDecomposed:
			continue
		case state.StatusMerged:
			landed++
		}
		total++
	}
	return landed, total
}

// printResult is the end of `aoa do`: what landed, how to take it, and for what
// did not, why and where the work is.
func printResult(w io.Writer, res api.DoResult, ws workspace, took time.Duration) {
	g := res.Goal
	landed, total := landedTasks(g)
	spent := clock(took)
	if g.CostUSD > 0 {
		spent += fmt.Sprintf(", $%.2f", g.CostUSD)
	} else if g.Tokens > 0 {
		spent += fmt.Sprintf(", %d tokens", g.Tokens)
	}
	fmt.Fprintln(w)
	if landed == 0 {
		fmt.Fprintf(w, "Nothing landed (%s). Your checkout and branches are as they were.\n", spent)
	} else {
		fmt.Fprintf(w, "%d of %s landed on %s (%s)\n", landed, plural(total, "task"), g.Branch, spent)
		if res.Check == "" {
			fmt.Fprintln(w, "UNCHECKED: no test command ran, so read the changes before you use them.")
		}
		fmt.Fprintf(w, "\n  see it    git diff HEAD...%s\n  take it   git merge %s\n", g.Branch, g.Branch)
	}
	header := false
	for _, t := range g.Tickets {
		if t.Status != string(state.StatusFailed) {
			continue
		}
		if !header {
			fmt.Fprintf(w, "\nDid not land:\n")
			header = true
		}
		fmt.Fprintf(w, "  ✗ %s\n      %s\n%s", shortTitle(t.Title), plainReason(t.FailReason), failTail(t))
		if t.Worktree != "" {
			fmt.Fprintf(w, "      its work so far: %s\n", ws.fromCheckout(t.Worktree))
		}
	}
	if header {
		fmt.Fprintf(w, "\n  details   aoa status %s\n", res.RunID)
	}
}

// runMarks are how a task's status is shown in a run's list.
var runMarks = map[state.TicketStatus]string{
	state.StatusPending: "· waiting", state.StatusReady: "· waiting",
	state.StatusClaimed: "▸ working", state.StatusRunning: "▸ working",
	state.StatusProposed: "▸ being checked", state.StatusAwaiting: "? waiting for your approval",
	state.StatusMerged: "✓ landed", state.StatusFailed: "✗ did not land", state.StatusDecomposed: "⑂ split up",
}

// renderRun is `aoa status` for an `aoa do` run: its tasks by number, where each
// stands, and what to do with what landed.
func renderRun(v api.StatusView, ws workspace) string {
	var b strings.Builder
	for _, g := range v.Goals {
		landed, total := landedTasks(g)
		fmt.Fprintf(&b, "run %s: %d of %s landed", g.ID, landed, plural(total, "task"))
		if g.CostUSD > 0 {
			fmt.Fprintf(&b, ", $%.2f", g.CostUSD)
		}
		b.WriteString("\n\n")
		for _, t := range g.Tickets {
			mark := runMarks[state.TicketStatus(t.Status)]
			if t.Unchecked {
				mark += ", unchecked"
			}
			fmt.Fprintf(&b, "  %s  %s\n      %s", strings.TrimPrefix(strings.TrimPrefix(t.ID, g.ID), "/"), shortTitle(t.Title), mark)
			if t.Attempts > 1 {
				words := " after %d attempts"
				if strings.HasPrefix(mark, "▸") { // the last of them is still going
					words = ", attempt %d"
				}
				fmt.Fprintf(&b, words, t.Attempts)
			}
			if t.FailReason != "" {
				b.WriteString(": " + plainReason(t.FailReason))
			}
			b.WriteString("\n" + failTail(t))
			if t.Worktree != "" {
				fmt.Fprintf(&b, "      its work so far: %s\n", ws.fromCheckout(t.Worktree))
			}
		}
		for _, h := range v.AgentsHeld {
			fmt.Fprintf(&b, "\n  %s\n", holdLine(h.Name, h.Kind, h.Until, h.Reason))
		}
		if landed > 0 {
			fmt.Fprintf(&b, "\n  see it    git diff HEAD...%s\n  take it   git merge %s\n", g.Branch, g.Branch)
		}
		if !v.Settled {
			fmt.Fprintf(&b, "\nNot finished. If no `aoa do` is running it, carry on with: aoa do --resume %s\n", g.ID)
		}
	}
	return b.String()
}

// failTail is the end of the check output that failed a task, set in under it,
// or "" when there is none.
func failTail(t api.TicketView) string { return outputTail(t.FailOutput) }

// outputTail is the last lines of a command's output, set in under what failed.
func outputTail(output string) string {
	if output == "" {
		return ""
	}
	tail := strings.TrimRight(lastLines(output, 6), "\n")
	return "        | " + strings.ReplaceAll(tail, "\n", "\n        | ") + "\n"
}

// indent sets every line of s in from the margin.
func indent(s string) string { return "    " + strings.ReplaceAll(s, "\n", "\n    ") }
