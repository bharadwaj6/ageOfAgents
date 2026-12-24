package agent

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// Unavailable is the error of an attempt that ended because the agent could not
// be used, which says nothing about the task: the same attempt works with
// another agent, or with this one later (ADR 024). A Backend returns it wrapped,
// for errors.As to find.
type Unavailable struct {
	Kind   api.InterruptKind // InterruptLimit, InterruptSignedOut, InterruptOutage or InterruptKilled
	Until  time.Time         // when the agent said it can be used again; zero when it did not say
	Detail string            // what it said
	Err    error             // the exit status behind it; may be nil
}

// Error implements error.
func (u *Unavailable) Error() string {
	if u.Err != nil {
		return u.Err.Error() + ": " + u.Detail
	}
	return u.Detail
}

// Unwrap implements errors.Unwrap.
func (u *Unavailable) Unwrap() error { return u.Err }

// What the harnesses say, by kind. The wording of claude and codex was captured
// from both CLIs against a local server answering with each failure
// (TestClassifyKnowsWhatTheHarnessesSay); the rest covers what other harnesses
// and HTTP APIs commonly say. Matched against a failed run's own explanation,
// never against an agent's prose.
var (
	limitRE = regexp.MustCompile(`(?i)hit your [^.\n]{0,60}limit|usage[ _]limit|\b(session|weekly|5-hour) limit reached|out of (extra )?usage|quota (exceeded|exhausted)|exceeded your current quota|insufficient_quota|reached its spend limit`)
	loginRE = regexp.MustCompile(`(?i)not (logged|signed) in|please run /login|sign in again|log ?in (again|required)|authentication (required|failed|error)|authentication_error|failed to authenticate|invalid (x-)?api[- ]key|(oauth|access|refresh) (session|token)[^.\n]{0,30} (expired|revoked|invalid)|(status|error|http)[ :]{1,3}401\b`)
	outRE   = regexp.MustCompile(`(?i)rate[ _-]?limit|too many requests|overloaded|at capacity|high demand|temporarily (limiting|unavailable)|credentials changed during refresh|service unavailable|(status|error|http)[ :]{1,3}(429|5\d\d)\b|connection (failed|error|refused|reset|closed)|unable to connect|waiting for network|stream disconnected|error sending request|network (error|is unreachable|unreachable)|no such host|could not resolve|fetch failed|ECONNREFUSED|ECONNRESET|ENOTFOUND|ETIMEDOUT|EAI_AGAIN`)
)

// asideRE matches a log line that does not say why a run ended: one that is not
// about an error.
var asideRE = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\S+\s+(TRACE|DEBUG|INFO|WARN)\b`)

// mcpRE matches a line about one of the user's MCP servers. Each has a sign-in, a
// connection and limits of its own, which say nothing about the agent's.
var mcpRE = regexp.MustCompile(`(?im)^.*(?:^|[^a-z])r?mcp(?:[^a-z]|$).*$`)

// classify reads a failed run's explanation and returns what made the agent
// unusable, or nil when the failure is the attempt's own.
func classify(detail string, now time.Time) *Unavailable {
	detail = strings.TrimSpace(mcpRE.ReplaceAllString(detail, ""))
	switch {
	case limitRE.MatchString(detail):
		return &Unavailable{Kind: api.InterruptLimit, Until: resetTime(detail, now), Detail: detail}
	case loginRE.MatchString(detail):
		return &Unavailable{Kind: api.InterruptSignedOut, Detail: detail}
	case outRE.MatchString(detail):
		return &Unavailable{Kind: api.InterruptOutage, Detail: detail}
	}
	return nil
}

// killed reports whether err is that of a process that died of a signal. One that
// passes on the death of what it runs, as shells do, exits with 128 and the number
// of the signal.
func killed(err error) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	code := exit.ExitCode() // -1 for a signal
	return code == -1 || code > 128 && code < 160
}

// killedBy is what a run that ended with err was interrupted by when it was
// killed, and nil when it was not. said is what it left on its way out.
func killedBy(err error, said string) *Unavailable {
	if !killed(err) {
		return nil
	}
	detail := "its process was killed (" + err.Error() + ")"
	if said != "" {
		detail += ": " + said
	}
	return &Unavailable{Kind: api.InterruptKilled, Detail: detail}
}

// resetRE finds the time a harness gives for its limit to end:
//
//	resets 7:40am (Asia/Calcutta)
//	resets Nov 17 at 11:30pm (Asia/Calcutta)
//	try again at 6:10 AM.
//	try again at Dec 26th, 2026 3:05 PM.
var resetRE = regexp.MustCompile(`(?i)(?:resets?|try again)(?: at| on)? (?:([a-z]{3,9}) (\d{1,2})(?:st|nd|rd|th)?,?(?: (\d{4}))?,?(?: at)? )?(\d{1,2})(?::(\d{2}))? ?([ap]m)\b(?: \(([A-Za-z0-9_+/-]+)\))?`)

// resetTime is the time detail says a limit ends at, or zero when it names none.
// A time of day is the next one after now, in the time zone given or else the
// local one.
func resetTime(detail string, now time.Time) time.Time {
	m := resetRE.FindStringSubmatch(detail)
	if m == nil {
		return time.Time{}
	}
	zone := time.Local
	if m[7] != "" {
		if z, err := time.LoadLocation(m[7]); err == nil {
			zone = z
		}
	}
	now = now.In(zone)
	hour, _ := strconv.Atoi(m[4]) // the pattern admits digits only
	minute, _ := strconv.Atoi(m[5])
	if hour < 1 || hour > 12 || minute > 59 {
		return time.Time{}
	}
	if hour %= 12; strings.EqualFold(m[6], "pm") {
		hour += 12
	}
	if m[1] == "" {
		at := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, zone)
		if !at.After(now) {
			at = time.Date(now.Year(), now.Month(), now.Day()+1, hour, minute, 0, 0, zone)
		}
		return at
	}
	month, err := time.Parse("Jan", strings.ToUpper(m[1][:1])+strings.ToLower(m[1][1:3]))
	if err != nil {
		return time.Time{}
	}
	day, _ := strconv.Atoi(m[2])
	year := now.Year()
	if m[3] != "" {
		year, _ = strconv.Atoi(m[3])
	}
	at := time.Date(year, month.Month(), day, hour, minute, 0, 0, zone)
	if m[3] == "" && at.Before(now.AddDate(0, -1, 0)) {
		at = at.AddDate(1, 0, 0) // said in December about January
	}
	return at
}

// httpUnavailable is classify for the native HTTP backends, where the status
// says what the text only hints at. nil when the status is the request's fault.
func httpUnavailable(status int, retryAfter, detail string, now time.Time) *Unavailable {
	u := &Unavailable{Detail: detail}
	switch {
	case status == 401:
		u.Kind = api.InterruptSignedOut
	case limitRE.MatchString(detail) && status >= 400:
		u.Kind = api.InterruptLimit
	case status == 429 || status >= 500:
		u.Kind = api.InterruptOutage
	default:
		return nil
	}
	if s, err := strconv.Atoi(retryAfter); err == nil && s > 0 {
		u.Until = now.Add(time.Duration(s) * time.Second)
	}
	return u
}

// apiError is a native backend's error for a response that is not a success.
func apiError(name string, status int, retryAfter string, body []byte) error {
	detail := fmt.Sprintf("status %d: %s", status, body)
	if u := httpUnavailable(status, retryAfter, detail, time.Now()); u != nil {
		return fmt.Errorf("%s api error: %w", name, u)
	}
	return fmt.Errorf("%s api error: %s", name, detail)
}
