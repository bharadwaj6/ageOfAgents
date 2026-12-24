package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// The outputs below are what claude 2.1.355 and codex 0.179.0 printed when each
// was pointed at a local server that answered with that failure (or at a closed
// port), shortened to the fields that matter. Both exit 1 every time.
const (
	claudeLimit = `{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"api_error":"usage_limit_reached","total_cost_usd":0,"usage":{"input_tokens":0,"output_tokens":0},"result":"You've hit your 5-hour limit · resets 6:10am (Asia/Calcutta)"}`
	claudeAuth  = `{"type":"result","subtype":"success","is_error":true,"api_error_status":401,"result":"Not logged in · Please run /login"}`
	claudeOver  = `{"type":"result","subtype":"success","is_error":true,"api_error_status":529,"result":"API Error: 529 Overloaded. This is a server-side issue, usually temporary — try again in a moment. If it persists, check your inference gateway (127.0.0.1:18474)."}`
	claudeDead  = `{"type":"result","subtype":"success","is_error":true,"api_error":"connection_failed","result":"API Error: Connection refused — a firewall or proxy may be blocking it (ECONNREFUSED)"}`

	codexStart = `{"type":"thread.started","thread_id":"01a2a510-0fc5-7bf0-953e-9febf4c59085"}
{"type":"turn.started"}
`
	codexLimit = codexStart + `{"type":"error","message":"You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), visit https://chatgpt.com/settings/usage to purchase more credits or try again at 6:10 AM."}
{"type":"turn.failed","error":{"message":"You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), visit https://chatgpt.com/settings/usage to purchase more credits or try again at 6:10 AM."}}
`
	codexAuth = codexStart + `{"type":"error","message":"Reconnecting... 1/1 (unexpected status 401 Unauthorized: invalid x-api-key, url: http://127.0.0.1:18472/v1/responses)"}
{"type":"error","message":"unexpected status 401 Unauthorized: invalid x-api-key, url: http://127.0.0.1:18472/v1/responses"}
{"type":"turn.failed","error":{"message":"unexpected status 401 Unauthorized: invalid x-api-key, url: http://127.0.0.1:18472/v1/responses"}}
`
	codexOver = codexStart + `{"type":"error","message":"Reconnecting... 1/1 (unexpected status 529 <unknown status code>: Overloaded, url: http://127.0.0.1:18474/v1/responses)"}
{"type":"turn.failed","error":{"message":"unexpected status 529 <unknown status code>: Overloaded, url: http://127.0.0.1:18474/v1/responses"}}
`
	codexDead = codexStart + `{"type":"error","message":"Reconnecting... waiting for network (Connection failed: error sending request)"}
{"type":"error","message":"Reconnecting... waiting for network (Connection failed: error sending request)"}
`
	codexDeadErr = `Reading additional input from stdin. Close stdin to start the turn.
2026-12-23T22:39:11.652547Z ERROR codex_models_manager::manager: failed to refresh available models: Connection failed: error sending request
`
)

const codexMCP = `Reading additional input from stdin. Close stdin to start the turn.
2026-12-24T12:04:02.413939Z  WARN codex_mcp_startup: MCP server unavailable server_name="docs" reason="authentication required; sign in to the MCP server"
2026-12-24T12:11:55.013850Z ERROR rmcp::transport::worker: worker quit with fatal: Transport channel closed, when AuthRequired(connection closed)
`

// runWith is a CLI Run whose harness printed out and errOut and exited with err.
func runWith(ctx context.Context, out, errOut string, err error) error {
	c := NewCLI("x", "x", nil)
	c.run = func(context.Context, string, string, ...string) (string, string, error) { return out, errOut, err }
	_, rerr := c.Run(ctx, Task{Title: "t"})
	return rerr
}

func TestClassifyKnowsWhatTheHarnessesSay(t *testing.T) {
	exit := errors.New("exit status 1")
	for name, c := range map[string]struct {
		out, errOut string
		want        api.InterruptKind // "" for a failure of the attempt's own
	}{
		"claude limit":      {claudeLimit, "", api.InterruptLimit},
		"claude signed out": {claudeAuth, "", api.InterruptSignedOut},
		"claude overloaded": {claudeOver, "", api.InterruptOutage},
		"claude no network": {claudeDead, "", api.InterruptOutage},
		"codex limit":       {codexLimit, codexDeadErr, api.InterruptLimit},
		"codex signed out":  {codexAuth, "", api.InterruptSignedOut},
		"codex overloaded":  {codexOver, "", api.InterruptOutage},
		"codex no sign-in":  {"", "Not logged in. Run `codex login` or set CODEX_API_KEY.", api.InterruptSignedOut},
		// Two codex processes renewing one sign-in at the same moment: the loser says
		// the first, and has only to try again.
		"codex renewed by another": {codexStart + `{"type":"turn.failed","error":{"message":"Account credentials changed during refresh."}}`, "", api.InterruptOutage},
		"codex sign-in expired":    {codexStart + `{"type":"turn.failed","error":{"message":"Your access token could not be refreshed because your refresh token has expired. Please log out and sign in again."}}`, "", api.InterruptSignedOut},
		"claude weekly":            {`{"type":"result","is_error":true,"result":"You've hit your Fable limit · resets Nov 17 at 11:30pm (Asia/Calcutta)"}`, "", api.InterruptLimit},

		"claude hit its own budget": {`{"type":"result","subtype":"error_max_budget_usd","is_error":true,"result":"Budget limit reached ($5)"}`, "", ""},
		"claude ran out of turns":   {`{"type":"result","subtype":"error_max_turns","is_error":true,"result":""}`, "", ""},
		"a crash":                   {"", "panic: runtime error: index out of range", ""},
		"nothing":                   {"", "", ""},
		// From a live run: one of the user's MCP servers was not signed in, and codex was.
		"codex, an mcp server signed out": {codexStart, codexMCP, ""},
		"claude, an mcp server is down":   {"", "Error: MCP server \"docs\" connection failed: ECONNREFUSED", ""},
		"codex needs an mcp server":       {codexStart + `{"type":"turn.failed","error":{"message":"required MCP servers failed to initialize: docs: authentication required"}}`, "", ""},
		"a warning it survived":           {codexStart, "2026-12-24T12:04:02.413939Z  WARN codex_core::client: stream disconnected, retrying", ""},
		"an error in its log":             {codexStart, codexMCP + codexDeadErr, api.InterruptOutage},
		"its own words at the end":        {codexStart + `{"type":"item.completed","item":{"type":"agent_message","text":"Not logged in is what the page shows now; rate limit tests pass."}}`, "", ""},
		"work about limits": {codexStart + `{"type":"item.completed","item":{"type":"agent_message","text":"Added the usage limit check; rate limit tests pass."}}
{"type":"turn.failed","error":{"message":"context window exceeded"}}`, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			err := runWith(context.Background(), c.out, c.errOut, exit)
			require.ErrorIs(t, err, exit)
			var u *Unavailable
			if c.want == "" {
				require.False(t, errors.As(err, &u), "%v", err)
				return
			}
			require.ErrorAs(t, err, &u)
			require.Equal(t, c.want, u.Kind)
		})
	}
}

// Why an agent was killed is told without what it had logged about other things.
func TestAKilledAgentIsReportedWithoutItsLog(t *testing.T) {
	_, cause, _ := failureDetail(codexStart, codexMCP+"panic: out of memory\n")
	require.Equal(t, "Reading additional input from stdin. Close stdin to start the turn.\npanic: out of memory", cause)
}

// is_error is a failure even when the exit status is not.
func TestAReportedErrorIsAnErrorWhateverTheExitStatus(t *testing.T) {
	var u *Unavailable
	require.ErrorAs(t, runWith(context.Background(), claudeLimit, "", nil), &u)
	require.ErrorContains(t, runWith(context.Background(), `{"type":"result","is_error":true,"result":"no idea"}`, "", nil), "no idea")
	require.NoError(t, runWith(context.Background(), `{"type":"result","is_error":false,"result":"done"}`, "", nil))
	// Codex retried and went on: the error it reported on the way is not one.
	require.NoError(t, runWith(context.Background(), codexOver[:len(codexStart)+150]+"\n"+`{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}`, "", nil))
}

// Codex waits for a lost network until it is stopped. Out of time, that is the
// network's fault; stopped by the user, it is nobody's.
func TestAHarnessLeftWaitingForTheNetwork(t *testing.T) {
	killed := errors.New("signal: terminated")
	var u *Unavailable

	late, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	require.ErrorAs(t, runWith(late, codexDead, codexDeadErr, killed), &u)
	require.Equal(t, api.InterruptOutage, u.Kind)
	recovered := codexDead + `{"type":"item.completed","item":{"type":"agent_message","text":"still working"}}`
	require.False(t, errors.As(runWith(late, recovered, "", killed), &u), "it had got through again: just slow")

	stopped, stop := context.WithCancel(context.Background())
	stop()
	require.False(t, errors.As(runWith(stopped, codexDead, codexDeadErr, killed), &u))
}

func TestResetTime(t *testing.T) {
	india, err := time.LoadLocation("Asia/Calcutta")
	require.NoError(t, err)
	now := time.Date(2026, 12, 24, 5, 0, 0, 0, india)
	local := time.Local
	t.Cleanup(func() { time.Local = local })
	time.Local = india
	for text, want := range map[string]time.Time{
		"resets 7:40am (Asia/Calcutta)":                 time.Date(2026, 12, 24, 7, 40, 0, 0, india),
		"resets 5am (Asia/Calcutta)":                    time.Date(2026, 12, 25, 5, 0, 0, 0, india),
		"resets 12am (Asia/Calcutta)":                   time.Date(2026, 12, 25, 0, 0, 0, 0, india),
		"resets 12pm (UTC)":                             time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC),
		"resets Dec 26 at 11:30pm (Asia/Calcutta)":      time.Date(2026, 12, 26, 23, 30, 0, 0, india),
		"resets Jan 2 at 9am (Asia/Calcutta)":           time.Date(2027, 1, 2, 9, 0, 0, 0, india),
		"more credits or try again at 6:10 AM.":         time.Date(2026, 12, 24, 6, 10, 0, 0, india),
		"or try again at Dec 26th, 2026 3:05 PM.":       time.Date(2026, 12, 26, 15, 5, 0, 0, india),
		"resets 9am (Nowhere/Known)":                    time.Date(2026, 12, 24, 9, 0, 0, 0, india),
		"try again in a moment":                         {},
		"resets 25:99pm":                                {},
		"You've hit your usage limit. Try again later.": {},
		"You've hit your 5-hour limit · it resets soon": {},
		"try again at Foo 26th, 2026 3:05 PM.":          {},
	} {
		got := resetTime(text, now)
		require.True(t, want.Equal(got), "%s: got %v, want %v", text, got, want)
	}
}

func TestHTTPFailuresAreClassified(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		status int
		after  string
		body   string
		want   api.InterruptKind
	}{
		{401, "", "bad key", api.InterruptSignedOut},
		{429, "30", "rate_limit_error", api.InterruptOutage},
		{429, "", `{"error":{"code":"insufficient_quota"}}`, api.InterruptLimit},
		{529, "", "overloaded_error", api.InterruptOutage},
		{400, "", "max_tokens is too large", ""},
	} {
		u := httpUnavailable(c.status, c.after, c.body, now)
		if c.want == "" {
			require.Nil(t, u)
			continue
		}
		require.Equal(t, c.want, u.Kind, c.body)
		if c.after != "" {
			require.Equal(t, now.Add(30*time.Second), u.Until)
		}
	}
}
