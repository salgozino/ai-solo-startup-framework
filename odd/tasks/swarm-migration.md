# Swarm migration: from a company of fixed agents to goal-driven swarms (50+ agents)

Status (closed for this cycle, 2026-12-08): **P0–P7 implemented and merged to master**, validated
against real models: the engine and CLI (#116), the control file outside the run dir (#117), the
dashboard (#118), seeding from an existing repository (#119), the agent sandbox (#120) and review scope
(#121). Open: P8 federation and P9 retiring the company path (T12, T13), and the follow-ups listed
under "Tasks".
Spike (design validation, throwaway): branch `spike/swarm`, commit `da94266`, evidence under
`cmd/swarmspike/evidence/` there. Implementation evidence: "Implementation runs" below.

## Objective

Run a swarm from one ambitious goal ("build an app that does X", "research topic Y"): a fixed root
coordinator staffs the work from a library of role agents, the swarm executes under hard budgets
and the fail-closed risk policy, a review panel looks at key deliverables from several angles, and
the human sees status, messages and progress and can steer.

## Specs (user decisions, 2026-12-06)

- S1 — One engine. Swarm replaces "company"; a company becomes a swarm template.
- S2 — Fixed root coordinator (today's CEO) + dynamic team leads, max depth 3. The human chats only
  with the root.
- S3 — Ephemeral workers with persistent identity and memory, behind a configurable concurrency pool.
  50+ agents defined/spawned, not 50+ processes alive.
- S4 — The coordinator proposes a team plan; the human approves it once; afterwards only risk and
  budget escalate.
- S5 — Agent library: `agents/<role>.md` with frontmatter. YAML only for global config. The goal is
  passed at runtime.
- S6 — "Several angles" = a role review panel on milestones/deliverables, not on every micro-task.
- S7 — Memory in two layers: framework blackboard (source of truth) + Engram over MCP, one namespace
  per swarm.
- S8 — Every message goes through the framework bus (logged, visible).
- S9 — Dashboard: extend the embedded UI + OpenTelemetry export; reuse existing tools where possible.
  Built after this plan is approved.
- S10 — Operator controls on any agent (pause, resume, kill, inject note, broadcast).
- S11 — Hard, fail-closed budgets (cost, wall clock, max agents, depth).
- S12 — Model tier per role.
- S13 — Workspace: one repo per swarm, one git worktree per worker; research writes an artifacts folder.
- S14 — Risk policy stays fail-closed, assigned per role from the library frontmatter.
- S15 — Validation: one real e2e run (pi + Haiku, small task) and a 50+ agent scale test on a fake
  provider. No dashboard prototype required.
- S16 — Single machine now; federation with a colleague's swarm is a later phase and must not be
  designed out.

## What the validation showed

| # | Question | Result | Evidence |
|---|----------|--------|----------|
| V1 | Does today's engine hold 60 declared agents? | Yes mechanically: materialize 45 ms, 300 tasks in 257 ms, no race reported. Two agents with the same role are rejected (`duplicate role "engineer"`). `ListTasks` took 180 ms for 300 tasks (race build) and runs on every state transition. | `cmd/company/scale_spike_test.go` on the spike branch |
| V2 | Does the proposed kernel scale past 50? | 852 agent instances / 853 tasks, 3 levels, concurrency capped at 32, 4,746 events, 5.9 s, 3 MB heap, `-race` clean. Fake agents drive the real MCP endpoint over HTTP. | `evidence/fake2.*` |
| V3 | Do budgets hold? | Task budget: over-asks rejected (6 `budget.denied`). Cost budget: swarm halted at $0.129 against a $0.10 cap — in-flight turns finish, so the overshoot is bounded by concurrency × one turn. | fake runs 3 and 4 (not saved) |
| V4 | Real e2e, app goal (pi 1.6.0 + `claude-haiku-4-5`) | Done in 2 m 12 s, 4 agents, $0.14. I re-ran the deliverable myself: 35 unit tests pass and the CLI prints the right counts. | `evidence/app1.*` |
| V5 | Real e2e, research goal with lead + review panel | Run 1: done, 14 agents, $0.78, 6.5 min — but the coordinator staffed the same work twice (a lead **and** its own researchers); both writers wrote `report/REPORT.md`, and nobody fetched a single source. | `evidence/res1.*` |
| V6 | Same goal after adding path ownership + an evidence reviewer | No duplicated work (1 `plan.overlap_rejected`). Researchers fetched primary sources (100+ `curl` calls each, URLs cited). The evidence reviewer rejected the report twice; the coordinator recovered with a fix task that the panel approved. **The run then ended `failed: budget exhausted` at $1.53 / $1.50, one coordinator turn before closing.** 14 agents, 14 min. | `evidence/res2.*` |
| V7 | Does Engram survive many concurrent agents? | 50 concurrent `engram mcp` processes × 10 saves on one isolated data dir: 500/500 ok, p50 23 ms, p99 120 ms. In the real runs agents saved 15 observations and searched before working. | `evidence/engram_conc.py` |
| V8 | Is the event log enough to draw the dashboard? | A 60-line projection of `events.jsonl` renders the swarm tree (status, agent, turns, cost per node), the message and verdict timeline, and totals. | `evidence/*.view.txt` |

Not validated — see "Open risks".

### What the runs changed in the design

1. **Path ownership is enforced by the kernel**, not asked for in a prompt. Run V5 duplicated ~45% of
   the spend and silently overwrote a file; V6 with ownership did not.
2. **Budget exhaustion pauses and escalates; it never fails the swarm**, and a reserve is held back for
   the closing turns of every delegating task. V6 lost a finished, approved result to a 3-cent overshoot.
3. **Research roles need web tools and an evidence reviewer.** Without them the report was written
   from model memory with no sources.
4. **A flat plan is fine for a small goal.** In V4 the coordinator used no lead and no panel, which was
   the right call; hierarchy is a capability, not a requirement.
5. **Haiku can coordinate** at this scale (tool vocabulary of 7 tools, zero nudges needed in 3 runs).
   A stronger coordinator tier is a quality choice, not a prerequisite.

## Target architecture

```
 human ── UI / CLI ──┐                                   ┌── OTel exporter ─▶ Phoenix / Langfuse / otel-desktop-viewer
                     ▼                                   │
              ┌──────────────── swarm kernel (core/swarm) ┴───────────────┐
 A2A edge ◀──▶│ event log (append-only) ─▶ projections: board, inbox, cost │
 (federation) │ scheduler: pool, deps, joins, budgets, review panels       │
              │ policy engine (existing, fail-closed)                      │
              └──────┬─────────────────────────────┬──────────────────────┘
                     │ swarm MCP tools (per-turn token = identity)         │
                     ▼                                                     ▼
        ephemeral provider turns (pi / claude / opencode)        Engram MCP (per swarm)
        cwd = the task's git worktree                            library: agents/<role>.md
```

- **Task** is the unit, not the agent. A task has a role, a brief, owned paths, deps, an optional
  review panel, a parent and a depth. An agent instance (`engineer-7`) is spawned for a task and
  lives across that task's turns.
- **Every agent turn ends in exactly one of**: closed its task, delegated (waits for all children,
  then resumes with their results), or neither (nudged once, then failed). This is today's
  round/park/resume loop generalized from "one peer" to "N children".
- **The event log is the source of truth.** The board, inboxes, costs and every dashboard view are
  projections. It replaces the per-agent whole-file JSON stores.
- **Tools the model gets** (validated set): `list_library`, `create_tasks`, `complete_task`,
  `submit_review`, `post_message`, `read_board`, `read_task`. Exposure is per role and per task and
  enforced server-side. Action intents (`telegram_send`, …) keep going through the policy engine.

### What is reused, what changes, what goes

| Today | Fate |
|-------|------|
| `adapters/{pi,claudecode,opencode}` | Kept. Add usage/cost to `ProviderResult`, `cmd.Dir`, live tool events. |
| `core/policy` (fail-closed, tokens) | Kept as is. Roles come from library frontmatter. |
| `transport/mcp` (intent tools, per-invocation token registry) | Kept and extended with the synchronous swarm tools. |
| `core/supervisor` rounds, park/resume, transcript, approvals | Semantics kept, re-homed in the kernel (N children, not one peer). |
| `core/supervisor/store.go` (whole-file rewrite per save) | Replaced by the event log. |
| `transport/a2a` server per agent + `PeerDirectory` (one role = one URL) | Leaves the inside of the swarm. Returns as the swarm's edge in the federation phase (see D1). |
| `config` `agents:` list in YAML | Replaced by the library. YAML keeps tenant, providers and tiers, limits, gateways, risk policy. |
| `ui/` (vanilla JS, SSE, Playwright suite) | Kept and extended; SSE switches from "full task list per change" to incremental events. |
| `cmd/company materialize` | Kept as an alias that runs the `company` template. |

## Decisions (settled 2026-12-07)

All four accepted as proposed. D3 changed shape: "modelos por defecto no lo tengo claro, quizas eso
si puede ir en el yaml" — tiers live in `swarm.yaml` (`tiers: {cheap: {provider, model}, ...}`) and a
role only names its tier. The test runs used Haiku on every tier.

### As proposed

- **D1 — A2A inside the swarm.** Earlier I said agents would keep talking A2A over HTTP even on one
  host. The runs argue against it: workers are ephemeral subprocesses with no endpoint, one run spawned
  852 instances, and the directory maps one role to one URL. Proposal: internal traffic goes over the
  kernel bus with a versioned, A2A-shaped message envelope; A2A is the swarm's **edge** (one Agent
  Card per swarm, inbound tasks land on the coordinator, outbound `delegate_external` uses the existing
  client). Federation stays possible; N listeners go away. Alternative: one A2A endpoint per library
  role — more moving parts, no benefit I can name on one machine.
- **D2 — Event log storage.** Proposal: one append-only JSONL per swarm + replay on start (what the
  spike did). Alternative: SQLite, better for cross-swarm queries, one more dependency. I would start
  with JSONL behind a port.
- **D3 — Default model tiers.** Proposal: workers and reviewers on Haiku, coordinator and leads on
  Sonnet. All three real runs used Haiku everywhere.
- **D4 — Default budget per swarm.** The runs cost $0.05–0.15 per Haiku turn with web work
  ($0.14 for 4 agents, $1.53 for 14). A 50-agent Haiku swarm lands around $5–8; with Sonnet leads,
  more. Proposal: default cap $5, 10% reserve for closing turns, pause-and-ask at the cap.

## Phases

Each phase is its own ODD feature (own task file, TDD, work-unit commits, PR) and leaves `go test ./...`
green. P1–P4 give a usable swarm from the CLI; P5–P7 make it safe and visible; P8–P9 finish.

- **P0 — Adapter groundwork** (no behavior change)
  - Capture usage and cost in `ProviderResult` for pi, claude, opencode.
  - Set `cmd.Dir` from `Options`. Surface tool start/end as a callback.
  - Re-verify the pi adapter on pi 1.6.0 (docs say 1.2.0; the spike ran the same flags on 1.6.0).
- **P1 — Kernel** (`core/swarm`)
  - Event log port + JSONL implementation + replay.
  - Board, scheduler (pool, deps, joins), budgets (tasks, depth, cost, wall clock, turns per task).
  - Fake provider in `core/port/fake`; scale test in CI: 100+ agents, 3 levels, `-race`.
- **P2 — Swarm tools** (`transport/mcp`)
  - The seven synchronous tools, per-turn token → task identity, per-role exposure.
  - Path ownership check; "closed and delegated in one turn" rejected (same rule as today's
    `finish_task`).
  - Policy engine wired for action intents; an escalation parks the task as `awaiting_approval`.
- **P3 — Library and CLI**
  - `agents/<role>.md` loader: `name`, `description`, `tier`, `can_delegate`, `tools`, `mcp_servers`,
    `allowed_actions`, `max_turns`. Unknown keys rejected, as the YAML loader does today.
  - `swarm.yaml` (global config). `company run --goal "..."`, `company serve`.
  - Starter library: coordinator, tech-lead, research-lead, product-owner, ux-designer, engineer, qa,
    researcher (web tools), writer, reviewer-security / -product / -cost / -evidence.
  - `company` template; port `examples/software-factory` to it and keep its `e2e.sh` passing.
- **P4 — Human gates**
  - Plan approval: the root's first `create_tasks` parks until approved (the spike auto-approved).
  - Budget pause → approve an extension → resume. Reserve for closing turns.
  - Operator controls: pause, resume, kill a task, inject a note, broadcast.
  - Crash recovery by replaying the log.
- **P5 — Workspace isolation**
  - Repo per swarm, worktree per work task, merge by the parent lead, conflicts become a fix task.
  - Research: artifacts folder, ownership by path only.
- **P6 — Shared memory**
  - Engram stdio MCP per turn, `ENGRAM_DATA_DIR` per installation, project = swarm id.
  - On finish, the coordinator writes a swarm summary to the user's own Engram project.
- **P7 — Dashboard**
  - Incremental SSE: `/api/swarms/{id}/events?after=<seq>`.
  - Views: swarm tree; message and verdict timeline; goal progress (tasks by state per workstream,
    budget burn); approvals inbox (plan, risk, budget); agent detail (turns, tool calls, cost).
  - Chat with the coordinator; operator controls from P4. UI auth token (today the API is open).
  - OTel exporter, optional: swarm = trace, task = span, turn = `invoke_agent`, tool = `execute_tool`.
  - Playwright coverage on the existing suite.
- **P8 — Federation** (later)
  - A2A edge per swarm, per-swarm identity and token, external peers, Engram cloud sync.
- **P9 — Retire the old path**
  - Remove per-agent listeners, `PeerDirectory`, the JSON stores. README and AGENTS.md rewrite.

## Dashboard research: what exists and what it saves us

| Tool | What it is | Verdict |
|------|-----------|---------|
| RelayRoom | Self-hosted hub: agents post to threads over MCP, live dashboard, wake budgets, governance. Postgres + Next.js + Hono, AGPL-3.0. | Closest in spirit. Built for long-lived interactive sessions in tmux, and AGPL. Borrow ideas: threads scoped by part, wake budget, ban/unban. |
| AgentChat, agent-dash | Live viewers for Claude Code Agent Teams (read `~/.claude/teams` / transcripts). | Tied to Claude Code's on-disk state. Borrow: task cards instead of raw JSON, per-agent status. |
| swarm-tools dashboard, RuFloUI, Adjutant | Dashboards for OpenCode Swarm, claude-flow and Gas Town. | Each reads its own orchestrator's state. Not reusable. |
| CCT swarm-dashboard | Post-hoc analysis of transcripts: agents × time timeline, message graph, summaries. Apache-2.0. | Offline. Best reference for the timeline view. |
| A2A Inspector | Protocol debugger for A2A agents. | Useful in P8 only. |
| Phoenix | One container, OTLP in, trace tree, cost, evals. | Recommended OTel target for local use. |
| Langfuse | OTLP in, agent graph view. Self-hosting needs ClickHouse and more. | Good if you already run it; heavy for one laptop. |
| otel-desktop-viewer | Single binary, OTLP in, local trace browser. | Zero-setup option. |

None of them can approve a plan, pause an agent or show progress against a goal for our kernel, so the
control plane stays ours — and stays small, because every view is a projection of the event log. What
OTel saves us is the trace waterfall, token analytics and prompt drill-down: we do not build those.
The GenAI agent span conventions are still marked "Development", so the exporter stays thin and optional.

Patterns taken from other swarms: shared task list with deps plus a mailbox (Claude Code agent teams);
a persistent coordinator, a merge queue and a durable work ledger (Gas Town / Beads); briefs with
objective, output format and boundaries, results passed as file references, effort scaled to the goal
(Anthropic's research system, which also reports ~15× the tokens of a chat and synchronous joins as its
main bottleneck — the same join model this plan uses).

## Open risks (not validated by the spike)

- **Git worktree per task and merges** (P5). The spike used one shared directory plus path ownership.
- **Plan approval, budget pause/resume, operator controls, crash replay** (P4). Designed, not run.
- **Risk-policy escalation inside a swarm** (P2). The spike had no action intents.
- **claude and opencode adapters in a swarm.** Only pi was run.
- **OTel export and the dashboard itself** (P7), by your decision.
- **Depth 3 with real models.** Real runs reached depth 2; depth 3 ran only on the fake.
- **Quality at 50+ real agents.** Scale was proven on the fake; the largest real run had 14 agents.
  Coordination quality with real models at 50 is unknown, and Anthropic's own report says coding
  parallelizes worse than research.
- **Synchronous joins.** A delegating task waits for all its children; one slow child blocks its parent.
- **Path ownership is advisory at the OS level** until P5: the kernel rejects overlapping plans, but
  nothing stops a `bash` call from writing elsewhere.
- **Messages to an agent whose task already finished are never read.** Delivery is at the next turn.

## Implementation runs (2026-12-07, `feat/swarm`)

Every run used the built `company swarm` CLI against real provider CLIs. Run directories are under
`.swarm/runs/` in the worktree (ignored by git).

| Run | What it exercised | Result |
|-----|-------------------|--------|
| v1-app (pi + Haiku) | Plan gate, reject with a reason, re-plan, approve, operator note, git worktrees, review panel, Engram | Done, 5 agents, $0.29, 4 min. First plan rejected from the CLI; the second followed the reason. I re-ran the deliverable: 18 tests pass, the three documented behaviors hold. The note ("state the exact number of unit tests") is in the final summary. **The coordinator never called `telegram_send` although the goal asked for it.** |
| v2-big (pi + Haiku) | Two workstreams, leads, 19 agents, pause/unpause, SIGKILL + resume, Ctrl-C + resume, budget pause + extend, evidence review with rework | Done, 22 tasks, $2.75 logged, 24 min active. I re-ran the deliverable: 114 tests pass; the report cites 8 URLs. Recovered three times from the log without redoing finished tasks. **Four defects found and fixed during the run** (below). |
| v3-claude (claude-code + Haiku) | The claude adapter in a swarm, risky action with a real model, verdict from the CLI | First attempt: both writers reported "permission denied" (defect 5). After the fix: done, 4 agents, $0.02; the model called `telegram_send`, the task parked, `swarm verdict t0 approve` released it. The send itself then failed with "no gateway is configured" — expected, this machine has no Telegram credentials. |
| v4-depth (pi + Haiku) | Three levels with real models, `kill` on a running task | root → tech-lead → research-lead → 3 writers ran at depths 1, 2, 3. `swarm kill t5` interrupted the pi process; the lead was resumed and re-staffed that file. First attempt hit defect 6; the lead then re-created finished tasks (defect 7, binary built before that fix), used up its 6 turns, and its review panel rejected the result twice for file length, so the lead task ended `failed` with its work integrated. The run was still open when this was written. |

| v5-cost (pi + Haiku) | Exact cost across SIGKILL of the kernel, resume and `kill`; budget pause; `wrapup` | Done, 6 tasks, $0.28 of a $0.30 cap. After the SIGKILL the log already held the two running turns' spend ($0.036 and $0.021); the killed task kept its $0.06. A shim teed pi's raw output: 51 model calls, $0.2777981, 89,758 in / 23,148 out / 114,926 cache-read tokens — identical to the kernel's log. `wrapup` canceled the one pending task and the coordinator closed inside the reserve, naming the two missing chapters. |

| v6-wall (pi + Haiku) | Wall-clock pause, `wrapup` and `budget --wall` after it, paused time not counted | Paused at the 30s limit once the running turn ended. First attempt: `wrapup` ran into the clock again and the swarm could not close (defect 10). After the fix `wrapup` closed it, naming the missing card. Second run: waited 68s paused, `budget --wall 2m` resumed it, finished with 76.8s active against 145s elapsed. |
| v7-fifty (pi + Haiku) | 50+ real agents | Done: 53 agents on 2 levels (4 leads, 44 writers, 4 reviewers), 6 turns at once, 5m18s, $1.38, no failed task, 48 merges without a conflict. I counted the result: 40 cards and 4 indexes, none under 8 lines. |
| v8-claudekill (claude-code + Haiku) | Cost of a killed claude turn, orphans after a hard kill | `swarm kill` on a running claude writer: its turn logged $0.0018 and 1,527 output tokens (before the fix: nothing). After SIGKILL of the kernel the claude process lived on for 13–38s (defect 11); with the fix, `resume` reported "stopped 1 agent process(es)" and the pid was gone. |
| v9-notify ×3, v10-parked (pi + Haiku) | A coordinator notifying on its own; `verdict reject`; wall clock while parked | In 3 of 3 goals that asked to be told on Telegram, with no instruction about the tool, the coordinator requested `telegram_send`. Two were rejected from the CLI (not sent, task still closed), one approved. v10 waited 97s parked against a 60s wall limit and finished with 60.2s active (defect 12 before the fix). |

| v11, v12-telegram (pi + Haiku, real Telegram gateway) | `.env` loading, real delivery of a risky (approved) and a safe action | Credentials came from the repo's `.env` (names printed, values never). First attempt: the swarm failed with "swarm stalled" while the send was in flight (defect 13). After the fix both runs logged `action.executed` and finished done; no token-shaped string in any run artifact. Receipt on the phone is for the user to confirm. |

| v13–v16-notify (pi + Haiku, real Telegram) | Framework notifications, all six kinds | `notify.sent` logged for `plan`, `done` (v13), `budget` (v14), `approval` (v15), `task_failed` and `failed` (v16). In v15 the first `task_failed` send failed on a connection reset **and its error carried the bot token** (defect 15). After the fix and a retry policy, v16 delivered both. Receipt on the phone is for the user to confirm. |

| smoke-opus-sol, smoke-bridge (two providers in one swarm) | A coordinator on Claude and everyone else on OpenAI | Both done, 4 agents each. pi's raw output confirms the models: coordinator `anthropic/claude-opus-5-5` (and, in the second run, `claude-bridge/claude-opus-5-5` with the extension), engineer, writer and reviewer `openai/gpt-6.2-sol`. A bridge turn reported tokens and a cost of 0. Only a two-file goal was run. |

Defects found by the real runs (each fixed with a regression test):

1. Two engineers that only ran the tests both committed the same `__pycache__` file; the merge
   conflicted and four tasks were lost. Fix: the workspace commits only the paths a task owns,
   reverts and reports the rest, and seeds a `.gitignore`.
2. A task with two failed dependencies was canceled twice (duplicate event).
3. `git checkout -- .` fails in a worktree with no tracked files; a lead's integration failed on it.
4. A finished task kept its paths forever, so the coordinator could not create a fix task for a
   delivered report. Fix: a follow-up created from above may own them again.
5. claude `-p` refuses Write/Edit/Bash without an explicit grant. Fix: `BuiltinTools` on the adapter.
6. A lead staffed its last-level task with another lead, which could neither delegate nor write.
   Fix: `create_tasks` refuses a delegating role at the last level.
7. A lead resumed after a second batch saw only that batch and staffed finished work again.
   Fix: the resume prompt lists every task it created.
8. Coordinators on pi had write tools and one copied a failed workstream's files itself.
   Fix: delegators get read-only built-ins on pi too.

9. A killed or interrupted turn logged $0. Fix: usage is logged as each model call reports it
   (`turn.usage`), and every adapter's error return keeps the usage it had.

10. After a wall-clock pause, wrap-up hit the clock again and the swarm could never close. Fix:
    the clock stops new work only; the pause says which limit closed it and the CLI hints `--wall`.
11. A kernel killed hard leaves its agent CLI running. Fix: pids recorded per turn, orphans still
    working inside the run directory are killed on the next start. claude now runs in its own
    process group and is interrupted before it is killed, which is also what makes its cost arrive.
12. A task parked on a risky action kept the wall clock running. Fix: the clock counts only time
    with a turn running.

13. While a gateway call was in flight the scheduler saw nothing running and failed the swarm as
    stalled. Only a real gateway is slow enough to show it. Fix: an action in flight counts as
    activity. Hit safe and approved actions alike.
14. `.env` was never read, so a token kept there was invisible. Fix: loaded from the working
    directory and next to the config; gateway credentials are then removed from the environment
    the agents inherit.

15. **Secret leak.** A failed Telegram request returned Go's `url.Error`, whose text is the whole
    URL, and the Bot API carries the token in the URL path: the token was printed to the terminal
    and written to `events.jsonl`. Pre-existing in `gateways/telegram`, so the company path had it
    too. Fix: `Send` strips the URL from every error. The two files were scrubbed; the token must
    be rotated. A notification is now retried twice before it is reported as failed.

16. The run closed the control API the moment the kernel returned, racing the response of the
    request that had ended it; the CLI reported "not reachable ... EOF" for a command that had
    worked. Found by CI as a flaky test, not by a real run. Fix: the API stops gracefully. The
    regression test reproduces the cut deterministically; the original flaky test did not fail in
    360 local repetitions, so "the flake is gone" rests on one green CI run.
17. `cmd/company/.swarm/latest` had been committed: the swarm tests wrote the last-run pointer
    next to the package. Removed; the tests use a temporary directory.

Also verified without real models: 221 agents on 3 levels under `-race` (`TestScale_*`), and the
whole CLI flow (plan gate, verdict, budget pause, operator commands, interrupt + resume) against
scripted providers with real git worktrees (`cmd/company/swarm_test.go`).

### Still not validated

### To review next session: a swarm cannot work on an existing repository

**Resolved 2026-12-07** by T10d (`odd/tasks/swarm-seed-repo.md`, PR #119): `swarm run --repo` starts
from a clone of an existing repository and delivers a local branch; since #120 agents cannot reach the
real project by absolute path either. The analysis below is kept as it was written.

Raised by the user after their first own run (2026-12-07, run `20261207-141253`): "lo de la
limitacion me preocupa un poco, anotalo para que lo revisemos en otra sesion".

- **What happens.** `adapters/gitworkspace` always creates a new, empty repository under
  `<run>/workspace/repo`, and every task works in a worktree of it. Nothing of the project the
  user launched from is there.
- **How it showed.** The goal asked for a dashboard of "the CLI where we are standing". The
  coordinator's first plan told the engineer to run `./company swarm --help` "from the repo root":
  that binary does not exist in the task's worktree. It was worked around by rejecting the plan
  with absolute paths to the binary and the run directory; the second plan used them and the run
  finished done.
- **Why it matters.** Goals of the kind "change this codebase" or "add a feature to this app" —
  the first kind the user named — cannot be done. Agents can still reach the real project by
  absolute path, outside the workspace, where path ownership and isolation do not apply.
- **To decide.** How a run gets its starting point (e.g. `--repo <path>` or a `workspace.seed`
  setting: clone or add a worktree of an existing repository at a given ref), where the result
  goes (a branch in the source repository, a PR, or the run directory as today), and whether
  agents may read outside the workspace at all.
- **Not started.** No design and no code yet.

Left for the user's own test run (config ready at `.swarm/opus-sol.yaml`, not in git):

- **Done 2026-12-07** (run `20261207-141253`): a real goal with the Opus coordinator and
  `gpt-6.2-sol` workers finished done (5 agents, $0.66), with plan reject/re-plan from the CLI and
  three Telegram notifications on the rotated token. The deliverable was re-run by hand and its
  numbers match the event log. The items below are kept as they were written before that run.


- **A real goal on stronger models.** Opus coordinator + `gpt-6.2-sol` workers ran only a two-file
  smoke test.
- **Telegram with the rotated token.** Delivery was validated before the rotation, not since.
- **The bridge as a swarm provider** ran once, on that same smoke goal.

Out of scope by the user's decision (2026-12-07): **opencode
as a swarm provider** ("lo dejamos afuera por ahora... probablemente migremos a opencode2"). It is
wired and unit-tested and was never run; treat it as untested until that decision changes.

Known limits, measured, not hypotheses:

- A coordinator asked to notify did so in 3 of 4 real runs (v1 did not). That is why the framework
  now sends the notifications itself (`notify.on`). Since 2026-12-08 the example library grants no
  agent action at all (see T17).
- If the `company` process is killed during a claude turn, that turn's cost is lost: claude reports
  cost only in its last line and nobody is left to read it.
- On every provider, a model call in flight at the moment of a kill is never reported.
- Orphan reaping needs `/proc`; outside Linux orphans are left alone.
- Scale with real models was run to 53 agents, not beyond.
- OTel export is not built, by decision. The dashboard (P7) was built afterwards (T11).

## Tasks

- T1 [S15] Research, baseline scale test, spike kernel, real e2e runs — inline — commit: da94266 on `spike/swarm` (done)
- T2 [S1–S16] This plan — inline — commit: 7129b06 (done)
- T3 [P0] Adapters report usage and honor a per-call working directory — inline — commit: 7129b06 (done)
- T4 [P1,P2,P4] `core/swarm` kernel — inline — commit: 0cb4f31 (done)
- T5 [P2] Swarm MCP tools — inline — commit: after 0cb4f31, "feat(mcp): synchronous swarm tools" (done)
- T6 [P5] `adapters/gitworkspace` — inline — commit: 5c8b928 (done)
- T7 [P3] `swarm.yaml` — inline — commit: 62b9d84 (done)
- T8 [P3,P4] Wiring, control API, `company swarm` CLI — inline — commit: 7a8173f (done)
- T9 [P3,P6] `examples/swarm` library, Engram wiring — inline — commit: "feat(examples): a starter swarm" (done)
- T10 Fixes from the real runs (defects 1–8) — inline — commits d8ee89f and the six `fix(...)`/`feat(pi)` commits after it (done)
- T10b Framework notifications (`notify.on`), `.env` loading, exact cost, wall clock, orphan reaping, Telegram token scrub — inline — commits 8b1d3eb..d0f42c1 (done)
- T10c Graceful control API stop, coordinator tier, provider notes, usage guide — inline — commits 58a16ac..f2b29d4 (done)
- T10d Seed a swarm from an existing repository — `odd/tasks/swarm-seed-repo.md` — PR #119, merged 12e2ba4 (done)
- T11 [P7] Dashboard — `odd/tasks/swarm-dashboard.md` — PRs #117 (control file) and #118, merged (done)
- T12 [P8] Federation — pending (later phase)
- T13 [P9] Retire the per-agent company path (per-agent listeners, `PeerDirectory`, JSON stores, the old
  `ui/`); port `examples/software-factory` to a swarm template; rewrite AGENTS.md for the swarm — pending
- T14 PR for `feat/swarm` — PR #116, merged ace6258 (done)
- T15 Sandbox every agent turn (bubblewrap) — `odd/tasks/swarm-sandbox.md` — PR #120, merged 93aaa29 (done)
- T16 Scope reviews to the task's brief — `odd/tasks/review-scope.md` — PR #121, merged 1cfc030 (done)
- T17 Remove `telegram_send` from the agents of the example library (the framework notifies) — inline — branch `chore/close-out` (done). Real run (pi + Haiku, $0.05) with a goal that asked to notify the owner: done, no action or approval event, the coordinator never tried to message
- T18 Swarm summary into the user's own Engram on finish (P6 leftover) — `odd/tasks/swarm-memory-summary.md` — branch `feat/swarm-memory-summary` (done)
- T19 Restrict the network of sandboxed agents — pending (separate task by decision)
- T20 Codex provider — out of scope for now; opencode stays untested as a swarm provider and is refused by the sandbox — pending
- T21 Dashboard extras: launch and resume runs from the UI, a real chat with the coordinator — pending

Deviations from the plan as written:
- TDD: tests were written together with each unit, not strictly before it.
- P3's "company template" and the port of `examples/software-factory` were not done (T13); `company
  materialize` is untouched and its tests are green.
- P6's "swarm summary into the user's own Engram on finish" was not done; the per-run store is wired. Done later as T18.
- P0's live tool-event callback was not done as such; per-turn transcripts (#118) cover it: pi steps are
  written as they stream and the dashboard reads them on demand.
- Added beyond the plan, at the user's request: framework notifications (`notify.on`), `.env`
  loading, a `coordinator` tier in the example library so the root can run on its own model.

Decisions taken after the plan (2026-12-07):
- D3 revisited: Claude through pi's own `anthropic/` provider, not the bridge. The user's usage
  page showed no extra charge for it, and it reports cost, which the bridge does not.
- The Codex login is pi's `openai` provider (`openai-codex` is legacy since pi 0.99.0).
- The agent-requested `telegram_send` stays in the risk policy for now; the user expects to
  remove it later, since the framework sends the notifications that matter. **Done 2026-12-08 (T17)**:
  the example coordinator no longer has it and the example `risk_policy` is empty; the action mechanism
  (allowed_actions, risk policy, verdict) stays for actions an owner chooses to grant.

## Log

- L1 (user): "quisiera modificar lo que tenemos aca para que podamos usar este mismo framework para el
  lanzamiento de swarms de agentes [...] traigas un plan completo de punta a punta para que este
  framework pueda ser migrado para manejo de swarms (>50) agentes (no necesariamnet todos corriendo en
  paralelo)."
- L2 (user): "por ahora, no necesitamos comunicacion entre distintas PCs, pero a futuro lo vamos a hacer".
- L3 (user decisions): Q1–Q17 accepted as recommended, except Q9 ("si podemos extender el UI embebido,
  bien. Usar OpenTelemetry [...] me suena a que si. Pero hace toda la investigacion") and Q15 ("1 y 2
  [...] Dashboard lo dejamos para luego del plan aprobado").
- L4 (evidence): see "What the validation showed". Real runs cost about $2.45 of Haiku usage in total.
- L5 (environment): pi 1.6.0, engram 3.6.0, go 1.27.0. `go test ./...` green on master before the spike.
- L6 (user, 2026-12-07): "las 4 deciiones estan bien, modelos por decto no lo tengo claro, quizas eso
  si puede ir en el yaml, para las pruebas avanza con eso [...] Valida tambien lo que no quedo validado.
  Avanza hasta tener el CLI, el dashboard lo vemos luego, pq voy a querer iterar un poco. Todo sale de
  un nuevo worktree" and "el worktree dentro de este mismo directorio, dentro de .worktree, asi nadie
  pierde permisos de escritura".
- L7 (verification): `go vet ./... && go test -race -count=1 ./...` green on `feat/swarm`. claude 2.1.330.
  Real runs cost about $3.3 of Haiku usage on top of the spike's $2.45.
- L8 (user, 2026-12-08): "hace la limpieza menor en odd, y saquemos lo de telegram_send de los agentes" —
  T17 and this close-out pass (task statuses, resolved sections marked as such).
