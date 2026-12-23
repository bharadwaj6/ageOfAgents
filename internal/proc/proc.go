// Package proc runs commands so that stopping one stops everything it started,
// and finds again a command that outlived the aoa process that started it.
package proc

import "time"

// WaitDelay is how long a cancelled command has between SIGTERM and SIGKILL. A
// few seconds is enough for an agent CLI to notice the signal and flush its
// state; the hard kill is the backstop that prevents a stuck one from holding
// its worktree forever.
const WaitDelay = 5 * time.Second
