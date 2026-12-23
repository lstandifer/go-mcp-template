# docs/plan

Planning, session-handoff, progress-tracking, and layout-standard documents for
`go-mcp-template`. These files keep multi-session work (for both people and
coding agents) grounded in one place so any new session can start from a clean
context without losing state or drifting from the architecture.

| File | Purpose |
| --- | --- |
| [`build-plan.md`](build-plan.md) | Vision, non-goals, architecture decisions, tool/prompt contract, and phased build plan with exit criteria |
| [`handoff.md`](handoff.md) | Current state, items waiting on a person, ordered next steps, and external environment notes — read at the start of every session |
| [`progress-checklist.md`](progress-checklist.md) | Phase-by-phase item and substep checklist with summary status table |
| [`project-layout-standard.md`](project-layout-standard.md) | Repository structure, security boundaries, deploy/secrets, CI, testing, and documentation rules |

## How these files work together

1. **Start of a session:** read `AGENTS.md`, the active phase in
   [`build-plan.md`](build-plan.md), and [`handoff.md`](handoff.md). Pick the
   next item from **Next, in order**.
2. **Start of an item:** append `(started YYYY-MM-DD)` to its line in
   [`progress-checklist.md`](progress-checklist.md) in the branch's first
   commit.
3. **Checkpoint (end of an item):** in the PR that finishes the work (never in a
   separate commit afterwards, so `main` never drifts behind):
   - tick `[x]` in [`progress-checklist.md`](progress-checklist.md), drop the
     started marker, add the issue or PR number, and update parent items and the
     summary table;
   - update [`handoff.md`](handoff.md) with the new current state and next
     steps (keep it concise — history belongs in git and issues);
   - when a phase closes, add its `**Completed YYYY-MM-DD**` note to
     [`build-plan.md`](build-plan.md).
4. **Clear context:** once the PR merges with CI green, a new session needs only
   `AGENTS.md`, the current phase in `build-plan.md`, and `handoff.md`.
