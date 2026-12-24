# ADR 003: Flat Orchestrator–Worker + Work-Stealing, One Deterministic Reconciler

## Status
Accepted. [ADR 015](015-aoa-is-a-backend.md) scopes the refusal of an LLM coordinator to `aoa`'s own
control plane: a front door that only submits, amends, approves or cancels is not a coordinator.

Corrected 2026-12-24: nothing pulls. The Scheduler picks each dependency-ready ticket, writes
`TicketClaimed` itself and hands the ticket to a worker, so no two workers ever contend for a claim.
The decision below is unchanged: one deterministic loop, no coordinator LLM, a concurrency cap.

## Context
Earlier designs used role hierarchies (a coordinator LLM, watchdog daemons, lifecycle managers) or many
controllers. Anthropic's multi-agent work shows the **flat orchestrator–worker** topology is the simplest
sound default; markets/leader-election add complexity that aligned coding agents do not need.

## Decision
A **single deterministic reconciler** (`internal/orchestrator`) runs the loop `observe → fold → diff →
act`. Idle worker capacity **pulls** the next dependency-ready ticket (work-stealing); there is no
coordinator LLM pushing assignments and no role personas. A **concurrency governor** caps in-flight workers
(backpressure). The reconciler is plain Go (sub-millisecond) — coordination cannot hallucinate and is
not a cognitive bottleneck. Recovery is a **single failure detector + crash-only restart** from the
durable log (replacing the multi-agent watchdog hierarchy).

## Consequences
- One small, testable, deterministic control component instead of a role hierarchy.
- Work self-balances; adding/removing workers is trivial.
- Tradeoff: weaker for *tightly coupled* tasks — mitigated by decomposing for locality and by the
  emergent task graph (ADR 006). Multi-node leader election is deferred until actually needed.

## Research basis
Anthropic orchestrator–worker pattern; Kubernetes reconciliation loops; actor-model "let it crash"
supervision; control theory (governor as backpressure). Of these, only the orchestrator–worker
pattern has a citation here (Anthropic, *How we built our multi-agent research system*); the rest are
standard engineering practice invoked by analogy, not evidence.
