# Swarm migration: from a company of fixed agents to goal-driven swarms (50+ agents)

Status: **PLAN — awaiting user approval. No production code changed.**
Spike: branch `spike/swarm`, worktree `.worktrees/swarm-spike`, commit `da94266` (throwaway, never merged).
Evidence: `cmd/swarmspike/evidence/` on that branch (event logs, rendered views, one delivered report).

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

## Decisions I need from you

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

## Tasks

- T1 [S15] Research, baseline scale test, spike kernel, real e2e runs — inline — commit: da94266 on `spike/swarm` (done)
- T2 [S1–S16] This plan — inline — uncommitted on master, awaiting approval
- T3.. — one ODD task file per phase P0–P9, created when the plan is approved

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
