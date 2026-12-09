# AI Solo Startup Framework

[![Built with Gentle-AI](https://raw.githubusercontent.com/Gentleman-Programming/gentle-ai/main/docs/assets/brand/built-with-gentle-ai.png)](https://github.com/Gentleman-Programming/gentle-ai)

A framework for running startups entirely by AI agents. You declare your company as a YAML file — tenant, agents, gateways, and risk policy — and the framework materializes it: each role agent gets a supervised task queue, an A2A endpoint, and a risk policy. The human interacts only with the CEO agent and approves risk escalations through a minimal monitoring UI.

Supports **pi** (the default), **Claude Code**, and **OpenCode** as provider backends, with per-agent model selection and per-agent system prompts.

Built on the [A2A protocol](https://a2a-protocol.org/latest/) (Linux Foundation).

## Swarms

Besides a company of fixed agents, the framework runs **swarms**: you give one goal, a
coordinator staffs it from a library of role agents, and the swarm works under hard budgets
and the same fail-closed risk policy. **Step-by-step guide:
[examples/swarm/README.md](examples/swarm/README.md).**

```bash
go build ./cmd/company
./company swarm run examples/swarm/swarm.yaml --goal "Build a CLI that ..."
# in another terminal, from the same directory:
./company swarm status          # task tree, gate, budget
./company swarm approve         # or: reject "<reason>"
./company dashboard --open      # or watch and steer every run from the browser
# change an existing project: start from a copy of it, get the result back as a local branch
./company swarm run examples/swarm/swarm.yaml --repo ~/code/my-app --goal "Add ..."
# review a change instead (a PR): the agents are told the diff from its merge base
./company swarm run examples/swarm/audit.yaml --repo ~/code/my-app --ref origin/feature/x --base origin/main \
  --goal-file examples/swarm/audit-goal.md
```

**How it works**

- **Tasks, not agents.** The coordinator creates tasks; each has a role, a brief, the paths it
  owns, dependencies and an optional review panel. An agent instance (`engineer-3`) is spawned
  per task and each of its turns is one ephemeral provider CLI run. A lead is a task whose role
  can delegate: it creates its own tasks and is resumed with their results.
- **The library is the team.** Every `agents/<role>.md` is a role: frontmatter (`name`,
  `description`, `tier`, `can_delegate`, `reviewer`, `allowed_actions`, `mcp_servers`,
  `max_turns`, `env`, `skills`) plus the system prompt as the body. `swarm.yaml` keeps only what is global:
  tiers (tier → provider and model), limits, workspace, memory, gateways, risk policy.
- **Skills keep roles short.** A role's prompt says how it works; what it knows can live in
  skills: [Agent Skills](https://agentskills.io/specification) directories (`<name>/SKILL.md`)
  under the directory that `skills:` names in `swarm.yaml`, shared by every role that lists them
  (`skills: [secure-coding-web]`). The framework never inlines a skill. It adds each one's
  name, description and path to the role's system prompt, mounts its directory read-only for
  that role only, and the agent reads it when its task calls for it. This works the same on
  pi, claude-code (passed as `--add-dir`) and opencode. A missing or invalid skill stops the
  swarm at start.
- **Measure a role before you change it.** `company swarm bench` runs a role on cases whose right
  answer is known, against other versions of it, through the same prompts, adapter and sandbox a
  swarm uses. Reviewers are graded on their verdict, workers by checks on the files they leave ([examples/swarm/bench](examples/swarm/bench/README.md)).
- **One event log.** `<run>/events.jsonl` is the source of truth; `status`, `events` and the
  dashboard are projections of it, and `company swarm resume` replays it after a crash
  or Ctrl-C without redoing finished work.
- **Git worktree per task.** A task works on its own branch, created from its parent's; only
  the paths it owns are committed (the rest is reverted and reported to its parent) and
  finished work is merged into the parent. The result is `<run>/workspace/repo`.
- **Review panels.** `review_by` on a task makes reviewer roles judge the deliverable before it
  counts as done: all approve → done; otherwise one rework with the objections, then failed.

**What stops and asks you**

| Gate | When | You answer with |
|------|------|-----------------|
| Plan | After the coordinator's first plan (`plan_approval: true`) | `swarm approve` / `swarm reject "<reason>"` |
| Risky action | A role asks for an action whose `risk` is `risky` | `swarm verdict <task> approve\|reject` |
| Budget | `max_usd` or `wall` is reached | `swarm budget --usd N` to continue, `swarm wrapup` to close with what exists |

A budget never fails a swarm: it pauses it. Both limits stop *new* work first: `reserve`
keeps part of `max_usd` for the turns that close delegated work, and the wall clock does not
hold those turns at all, so `wrapup` can always close what exists. `wall` counts only the time
with at least one turn running: waiting for you, or a stopped process, costs nothing.

**Notifications.** `notify.on` in `swarm.yaml` makes the framework itself message you through
the gateway, with the command to run when a decision is waiting:

| Value | Sent when |
|-------|-----------|
| `plan` | the coordinator's plan awaits your approval |
| `approval` | a risky action awaits your verdict |
| `budget` | the swarm paused on its cost or wall-clock limit |
| `done` / `failed` | the swarm ended |
| `task_failed` | one task failed (the swarm goes on) |

No agent decides these, the text is built by code, and the risk policy does not apply. Each one
is logged as `notify.sent` or `notify.failed`. Agents do not message you: the example library grants
no action. The mechanism stays for actions you choose to grant (`allowed_actions` on a role plus an
entry in `risk_policy`; a risky one waits for your verdict).

**Steering**: `pause` / `unpause`, `kill <task>` (cancels everything below it),
`note <task> "<text>"` and `broadcast "<text>"` (read at the task's next turn). Run
`company swarm help` for all commands.

**Known limits**

- A delegating task waits for *all* its tasks before it is resumed; one slow task holds its parent.
- A message to a task that is running is read only if that task runs another turn.
- Cost is what the provider CLI reports, so it is the CLI's estimate from token counts, not an
  invoice. With pi it is logged per model call as it happens (`turn.usage`) and survives a
  killed task or a crashed process; it was checked to the cent against pi's raw output.
  claude-code reports cost only in its final line: a canceled turn is interrupted first so
  that line still arrives, but if the `company` process itself is killed during a claude turn,
  that turn's cost is lost. On every provider, a model call in flight at the moment of a kill
  is never reported.
- After a crash, `swarm resume` first stops the agent processes the dead run left behind
  (recorded in `<run>/pids`). The check that a recorded pid is still ours needs `/proc`, so
  outside Linux orphans are left alone.
- `memory.engram` and per-role `mcp_servers` work with the pi provider only.
- When a swarm ends, a summary of the run is saved into your own Engram (project: the repository's
  name) if the `engram` CLI is installed; `memory: {summary: off}` turns it off.
- Every agent turn runs in a bubblewrap sandbox that sees only its own task folder, a private
  `/tmp` and a fake `$HOME` (details and limits: [examples/swarm/README.md](examples/swarm/README.md#the-sandbox)).
  The network is not restricted.
- The dashboard (`company dashboard`) listens on loopback only unless `--allow-remote`, and
  signs the browser in with a token printed at start (kept in an HttpOnly cookie). Turn
  transcripts are masked for secrets before they are written, but masking is a safety net:
  a credential in an unusual shape can still show.
- The control API listens on loopback with a per-run token. The token is kept outside the run
  directory, where the agents work: `$XDG_RUNTIME_DIR/asf/runs/<hash of the run path>.json`
  (0600, directory 0700; `<tmp>/asf-<uid>/runs` without `$XDG_RUNTIME_DIR`). With the sandbox on
  (the default) agents cannot see that directory at all; with `sandbox: off` they run as your
  Linux user and could find it.
- opencode as a swarm provider is out of scope for now: it is wired, but was never run.
- Gateway credentials are read from the environment or from a `.env` in the working directory
  or next to `swarm.yaml` (the environment wins; only variable names are printed). Once the
  gateway holds them they are removed from the environment the agents inherit. Other variables
  in `.env` are inherited by the agents like the rest of the environment.

## What works today

| Capability | What you actually get |
|------------|----------------------|
| **Company as one file** | `company.yaml` declares tenant, agents, providers, models, personas, gateways, and risk policy. Unknown keys and inline secrets are rejected at load time, before anything starts. |
| **Per-agent runtime** | Each agent gets its own loopback A2A endpoint, its own task queue, and its own persisted task store. |
| **Two providers** | Claude Code and OpenCode, with per-agent model selection and per-agent system prompt files. |
| **Isolation by default** | Isolation flags are always applied, with no opt-out — see [Agent isolation](#agent-isolation) for the one accepted gap. |
| **Risk policy, fail-closed** | Every action an agent wants to take is classified before it runs. An action kind that is not declared in `risk_policy` is **denied**, never allowed by default. |
| **Human approval** | A risky action pauses the task at `INPUT_REQUIRED` and waits for you to approve or reject in the UI. Nothing executes until you decide. |
| **Crash recovery** | Open tasks survive a restart: in-flight work is re-submitted and pending approvals stay approvable. |
| **One-hop delegation** | The CEO can hand a task to a peer agent (e.g. the engineer) over A2A and block for the result. |
| **Telegram (outbound)** | An approved action sends *you* a Telegram message. The bot never listens for inbound messages. |
| **Multi-tenancy** | One tenant per process, enforced at the transport edge. Requests for a foreign tenant are rejected before any work runs. |
| **Authenticated A2A** | Every inbound A2A request requires a Bearer token, checked with a constant-time compare, before the tenant check. |

## What is NOT supported yet

Read this before you design around the framework. These are known gaps, not bugs.

| Gap | What it means in practice |
|-----|---------------------------|
| **No conversation between agents** | Every task is **single-shot**. The CEO delegates once, receives one answer, and the peer's subprocess has already exited. There is no second turn to send feedback into — so the **CEO cannot loop with the engineer to refine a plan**. To iterate, *you* send a new task. |
| **No memory across tasks** | An agent receives the raw task text and nothing else. There is no conversation history, no prior-task context, and no shared state between runs. |
| **Chained approval is not wired** | If a delegated peer hits a risky action and escalates, the *delegating* task fails immediately. Only the agent you talk to directly can hold an approval. |
| **The UI only shows the first agent** | The monitoring UI is bound to the CEO. A peer agent's tasks are invisible and its escalations are unapprovable. This is the prerequisite for chained approval. |
| **The UI has no authentication** | `POST /api/send`, `/api/approve`, and `/api/reject` are open to anyone who can reach the port. Keep it on loopback. |
| **Only `risky` is honored** | In `risk_policy`, the `risk` field is only compared against `"risky"`. Any other value — including a typo — falls through and the action **executes silently**. Denial today comes from `allowed_roles` or from an undeclared action kind, not from a `risk` level. |
| **No process supervision** | "Supervisor" means a task-lifecycle state machine, not a daemon. There is no long-running agent process, no health probe, no restart-on-crash. Provider CLIs are ephemeral: one subprocess per task. |
| **Telegram is the only gateway** | `email` is accepted by the channel allow-list but no email gateway exists. Every non-delegation action is routed to Telegram. |
| **Streaming is advertised, not used** | The Agent Card declares `streaming: true`, but the framework's own client never opens a stream. |
| **No live-CLI end-to-end coverage** | The full two-agent delegation flow is exercised against test doubles, not against real `claude` / `opencode` binaries in CI. |

## Quickstart

### 1. Install

```bash
git clone https://github.com/salgozino/ai-solo-startup-framework.git
cd ai-solo-startup-framework
go build ./cmd/company
```

### 2. Create your company

Create a `company.yaml`:

```yaml
tenant: acme
auth_token_env: COMPANY_A2A_TOKEN   # required: Bearer token env var for the A2A transport

agents:
  - name: ceo
    role: ceo
    # provider omitted → pi (the default)
    model: openai/gpt-6-luna
    system_prompt: agents/ceo.md   # optional: per-agent persona file

  - name: engineer
    role: engineer
    provider: claude-code
    model: sonnet

gateways:
  telegram:
    token_env: TELEGRAM_BOT_TOKEN
    recipient_env: TELEGRAM_OWNER_ID

risk_policy:
  telegram_send:
    risk: risky
    allowed_roles:
      - ceo
```

#### Supported providers

| Provider | CLI binary | `provider` value |
|----------|-----------|-----------------|
| [pi](https://pi.dev) (default) | `pi` | `pi` (or omit `provider`) |
| [Claude Code](https://docs.anthropic.com/en/docs/claude-code) | `claude` | `claude-code` |
| [OpenCode](https://opencode.ai) | `opencode` | `opencode` |

#### Round limit

The optional `max_rounds` field (any provider) caps the provider rounds of one task for that
agent. It defaults to `8` and must be an integer from `1` to `50`; anything else fails startup
with an error naming the agent and the field. When a delegating task reaches the cap it fails
with `supervisor: provider round limit (N) exhausted after delegation`. The agent is not told
its budget automatically, so the system prompt should state it (and reserve the last round for
the final action).

```yaml
agents:
  - name: ceo
    role: ceo
    max_rounds: 12
```

#### Model selection

The `model` field is optional. When set, the adapter passes `--model <model>` to the CLI.

- **pi**: `provider/id` or a bare `id`, optionally with a `:<thinking>` suffix (e.g. `openai/gpt-6-luna`, `sonnet:high`). The model is checked at startup against `pi --list-models` (with the agent's `extensions` loaded), so a typo fails materialize instead of every task.
- **Claude Code**: accepts aliases (`sonnet`, `opus`) or full names (`anthropic/claude-sonnet-4-20250514`)
- **OpenCode**: requires `provider/model` format (e.g. `openai/gpt-4o`, `opencode/mimo-v2.5-free`)

When omitted, each CLI uses its configured default model.

#### Agent isolation

All agents run in **isolated mode** by default, independent of the user's local environment:

| Provider | Isolation flags |
|----------|----------------|
| pi | `-ne --no-session --no-skills --no-prompt-templates --no-context-files --no-approve --offline` — always applied; with MCP also `-e builtin:mcp` + the adapter's own extension and `--tools read,bash,edit,write,mcp__framework__<kind>,...` (exact tool names, never a prefix pattern) |
| Claude Code | `--no-session-persistence --setting-sources "" --disable-slash-commands` — always applied |
| OpenCode | `--pure` — always applied |

These flags are unconditional — there is no opt-out. Isolation is a security baseline, not a feature.

`--safe-mode` is deliberately not used for Claude Code: it disables MCP servers along with
everything else, which would make the framework's own MCP wiring permanently unreachable. The
flags above are the closest substitute that keeps MCP working, but they do not fully replicate
`--safe-mode`'s isolation — CLAUDE.md auto-discovery, plugins, custom commands/agents, and output
styles/workflows/themes/keybindings still load normally, because no flag in the installed CLI
disables them while leaving MCP reachable. See `AGENTS.md` for the full rationale.

For pi, `-ne` disables every discovered, configured, and built-in extension — including
providers that come from extensions (such as `pi-claude-bridge`). Add the ones an agent needs
with the pi-only `extensions` allowlist:

```yaml
agents:
  - name: ceo
    role: ceo
    model: claude-bridge/claude-sonnet-4-6
    extensions:
      - /home/me/.pi/agent/npm/node_modules/pi-claude-bridge   # installed package dir; `~` is not expanded
      - builtin:llama.cpp
```

- Each entry is a file or directory path (relative paths resolve against `company.yaml`; it must
  exist at startup) or a `builtin:<name>` reference.
- Package sources (`npm:`, `git:`, URLs) are rejected at load: pi silently ignores them on `-e`.
- `extensions` is rejected for any provider other than `pi`.
- When the framework's MCP server is wired, `--tools` hides every tool except the four built-ins
  and the framework's own MCP tools, so tools registered by these extensions are not callable;
  use them for providers, not for extra tools. Ambient MCP servers from `~/.pi/agent/mcp.json`
  still connect but their tools are hidden for the same reason.

To give a pi agent its own tools (e.g. a browser for a QA agent), declare stdio MCP servers with
the pi-only `mcp_servers` field:

```yaml
agents:
  - name: qa
    role: qa
    mcp_servers:
      chrome-devtools:
        command: npx
        args: ["chrome-devtools-mcp", "--headless", "--isolated"]
```

- Server names must match `^[a-z0-9][a-z0-9_-]*$`, cannot be `framework`, and, after mapping
  `-` to `_`, must not contain `__` or end with `_`; two names that differ only in `-` and `_`
  are rejected (pi treats them as the same server); `command` is
  required; unknown keys are rejected. `mcp_servers` is rejected for any provider other than `pi`.
- The `--tools` allowlist names MCP tools **exactly**, never by `mcp__<name>__*` prefix, so an
  undeclared ambient MCP server (any name, e.g. `chrome_devtools__prod`) exposes no callable
  tool. The framework server contributes `mcp__framework__<kind>` for every `risk_policy`
  action kind plus `finish_task`. Each declared server is **probed once at startup**
  (materialize): the framework spawns it, runs the MCP `initialize` handshake, lists its tools
  (following pagination) within a 30-second bound, and closes it. Its tools are allowlisted as
  `mcp__<name>__<tool>`, with every character outside `[A-Za-z0-9_]` in either part replaced by
  `_` (pi's naming), so `chrome-devtools`'s `take_snapshot` is `mcp__chrome_devtools__take_snapshot`.
  Materialize aborts, before any server binds, when a probe fails or times out, when a server
  exposes zero tools, when two of its tools normalize to the same name (pi would hash-suffix
  them), or when a normalized tool name (or a `risk_policy` action kind) contains `__` or starts
  with `_`; each error names the server or kind. These name rules keep `mcp__<server>__<tool>`
  parseable one way, so no other server/tool pair, declared or ambient, can produce an
  allowlisted name. Tools a server adds **after** startup are not callable
  (fail closed): restart the company to pick them up. `command` and `args` are written to a
  temporary extension file, so do not put secrets in them.
- Residual: an ambient `~/.pi/agent/mcp.json` server with exactly the same name as a declared
  server (or `framework`) replaces it in pi, because pi gives `mcp.json` precedence over
  registered servers. Do not reuse those names in your own pi config.
- **These tools are not action intents and bypass the risk policy.** The framework neither
  gates nor audits their calls; declaring a server is an explicit grant by the company owner.

#### System prompts and the `agents/` folder

The optional `system_prompt` field declares a per-agent persona file:

```yaml
agents:
  - name: ceo
    role: ceo
    provider: claude-code
    system_prompt: agents/ceo.md   # relative to company.yaml
```

- The path is resolved relative to the directory of `company.yaml`.
- The file must exist at startup; the framework fails fast with a descriptive error if it is missing.
- **pi**: the file is passed via `--append-system-prompt <absolute-path>` (appended to pi's own system prompt).
- **Claude Code**: the file is passed via `--system-prompt-file <absolute-path>`.
- **OpenCode**: the file content is read once at startup and prepended to every task as `[SYSTEM]\n{content}\n\n`.

Convention: keep all agent persona files in an `agents/` folder next to `company.yaml`:

```
company.yaml
agents/
  ceo.md
  engineer.md
```

When `system_prompt` is absent, agents start normally with only the isolation flags applied.

### 3. Set environment variables

```bash
# COMPANY_A2A_TOKEN authenticates every A2A request (Bearer auth) — required
export COMPANY_A2A_TOKEN="your-a2a-bearer-token"
export TELEGRAM_BOT_TOKEN="your-bot-token"
export TELEGRAM_OWNER_ID="your-telegram-user-id"
```

### 4. Run

```bash
./company materialize company.yaml
```

The monitoring UI starts at `http://127.0.0.1:8080`. Override the port with:

```bash
export COMPANY_UI_ADDR="127.0.0.1:9090"
```

> **Warning:** the UI has **no authentication**. Anyone who can reach the port can send tasks
> and approve risky actions. Keep it bound to loopback — do not bind it to `0.0.0.0`.

### 5. Interact

Open **`http://127.0.0.1:8080`** — this is the primary way to interact with your company. The UI lets you:

- Send tasks to the CEO agent
- Monitor task state in real time; tasks an agent delegates to other agents appear nested under the delegating task
- Approve or reject risky actions (e.g. sending a Telegram message)
- Request changes on a finished CEO task (see below)

**What happens when you send a task:**

1. CEO receives the task via A2A
2. If the task involves a risky action (like `telegram_send`), it escalates to `INPUT_REQUIRED`
3. The task appears in the UI with Approve/Reject buttons
4. Approve → the action executes via Telegram (outbound message to you)
5. Reject → the task is rejected, nothing is sent

> **Note:** The Telegram gateway is outbound only — you don't send messages to the bot,
> the bot sends messages to you after you approve the action in the UI.

**Requesting changes on a finished task:**

Every terminal CEO task (`COMPLETED`, `FAILED`, `REJECTED` or `CANCELED`) has a
**Request changes** button. Write what you want different and press **Send**: the framework
starts a *new* CEO task linked to the old one (the old task is left untouched). The new task
inherits the whole thread — the previous transcript, its outcome and your message — and is
shown nested under the task it follows. Rounds are counted only from the follow-up's own turns.

The same flow is available over HTTP:

```bash
curl -X POST http://127.0.0.1:8080/api/follow-up \
  -H 'Content-Type: application/json' \
  -d '{"task_id": "<id as listed by /api/tasks>", "message": "not what I wanted, do X instead"}'
```

`/api/tasks` marks the eligible tasks with `"can_follow_up": true`. `task_id` is the task's
`verdict_id` (or `task_id` when absent). Responses: `202 {"ok":true}`
when submitted; `400` for an invalid body or blank message; `404` when no CEO task has that id
(tasks of other agents included); `409` when the task has not finished. A refused request
creates no task.

#### Advanced: direct A2A endpoint

The output also shows each agent's A2A endpoint URL:

```
wire: agent "ceo" started at http://127.0.0.1:54321 (role=ceo)
wire: agent "engineer" started at http://127.0.0.1:54322 (role=engineer)
```

You can send tasks directly via the A2A `/invoke` endpoint (useful for scripting or integration):

```bash
curl -X POST http://127.0.0.1:54321/invoke \
  -H "Content-Type: application/json" \
  -d '{
    "jsonrpc": "2.0",
    "method": "SendMessage",
    "params": {
      "tenant": "acme",
      "message": {
        "messageId": "msg-001",
        "role": "user",
        "parts": [{"text": "Send a telegram saying hello"}]
      }
    },
    "id": "1"
  }'
```

Replace `54321` with the port from your output.

## Architecture

```
company.yaml
    │
    ▼
┌─────────────────────────────────────────┐
│  company materialize                    │
│  (composition root — wire.go)           │
├─────────────────────────────────────────┤
│  CEO Supervisor    │  Engineer Supervisor│
│  ├─ A2A endpoint   │  ├─ A2A endpoint   │
│  ├─ Task queue     │  ├─ Task queue     │
│  └─ Task store     │  └─ Task store     │
├─────────────────────────────────────────┤
│  Shared: policy engine, MCP server,     │
│          gateway, peer directory        │
└─────────────────────────────────────────┘
```

## Key Concepts

- **Company as code**: Your company is a YAML file, reviewable in a PR, version-controlled
- **Agent isolation**: Agents always run with isolation flags (`-ne` plus no skills/templates/context files/session for pi, `--no-session-persistence --setting-sources "" --disable-slash-commands` for Claude Code, `--pure` for OpenCode), independent of local config — see [Agent isolation](#agent-isolation) for the accepted tradeoff
- **System prompts**: Per-agent persona files enforce declared roles; loaded once at startup
- **Risk policy**: Every action is classified before it runs — permitted, escalated to you, or denied. Undeclared action kinds are denied, not permitted (see [What is NOT supported yet](#what-is-not-supported-yet) for the current `risk` field limitation)
- **Human-in-the-loop**: Risky actions escalate to the monitoring UI for approval
- **Multi-tenancy**: Multiple companies run on the same machine without interference
- **A2A protocol**: Agents communicate via standard A2A endpoints on loopback

## Development

```bash
# Run all tests
go test ./...

# Run with race detector
go test -race ./...

# Build
go build ./cmd/company
```

### UI tests

The monitoring UI has browser tests (Playwright, Chromium) in `ui/e2e`. They run the real
`ui.UIHandler` against an in-memory fake backend (`ui/e2e/fakeserver`), so no provider CLI or
network is needed. Requires Go and Node 22+.

```bash
cd ui/e2e
npm ci
npx playwright install chromium   # first time only
npx playwright test
```

Playwright starts the fake server itself (`go run ./ui/e2e/fakeserver`, port 18080). CI runs the
same suite in the `ui-e2e` job.

## License

MIT — see [LICENSE](LICENSE) for details.
