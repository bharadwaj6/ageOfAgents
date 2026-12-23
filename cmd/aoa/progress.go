package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/bharadwaj6/ageOfAgents/internal/config"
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
	spent0  float64              // what the run had cost before this process
	events  chan api.Event
	done    chan struct{}
}

// newProgress starts printing to out. before is what the log already holds, for
// a run that is carried on with.
func newProgress(out io.Writer, before []api.Event, pricing map[string]float64) *progress {
	p := &progress{
		out: out, live: isTerminal(out), begin: time.Now(), pricing: pricing,
		s: state.New(), started: map[string]time.Time{},
		// Sized so that a slow terminal never holds up the Event Log's lock.
		events: make(chan api.Event, 4096), done: make(chan struct{}),
	}
	for _, e := range before {
		p.apply(e)
	}
	p.spent0 = p.s.Spend.CostUSD(pricing)
	go p.loop()
	return p
}

// observe is the ledger's append hook.
func (p *progress) observe(e api.Event) { p.events <- e }

// close prints what is still queued and stops.
func (p *progress) close() {
	close(p.events)
	<-p.done
}

func (p *progress) loop() {
	defer close(p.done)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case e, ok := <-p.events:
			if !ok {
				p.clear()
				return
			}
			if line := p.apply(e); line != "" {
				p.clear()
				fmt.Fprintln(p.out, line)
				p.count()
			}
		case <-tick.C:
			p.clear()
			p.count()
		}
	}
}

// clear wipes the counting line, and count draws it again.
func (p *progress) clear() {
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
		if _, again := p.started[t.ID]; again {
			return ""
		}
		p.started[t.ID] = e.Timestamp
		return p.paint("36", "  ▸ ") + n + " " + shortTitle(t.Title)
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
		return "check failed: " + strings.TrimPrefix(strings.TrimPrefix(reason, "verification failed: "), "sh -c ")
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
		line += ", with " + agentList(cfg.FallbackBackends, ", then ") + " to take over if it fails"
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
				fmt.Fprintf(&b, " after %d attempts", t.Attempts)
			}
			if t.FailReason != "" {
				b.WriteString(": " + plainReason(t.FailReason))
			}
			b.WriteString("\n" + failTail(t))
			if t.Worktree != "" {
				fmt.Fprintf(&b, "      its work so far: %s\n", ws.fromCheckout(t.Worktree))
			}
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
func failTail(t api.TicketView) string {
	if t.FailOutput == "" {
		return ""
	}
	tail := strings.TrimRight(lastLines(t.FailOutput, 6), "\n")
	return "        | " + strings.ReplaceAll(tail, "\n", "\n        | ") + "\n"
}

// indent sets every line of s in from the margin.
func indent(s string) string { return "    " + strings.ReplaceAll(s, "\n", "\n    ") }
