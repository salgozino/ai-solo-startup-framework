# Example: a swarm

You give one goal. A coordinator staffs it from the roles in [agents/](agents), the swarm works
under the limits in [swarm.yaml](swarm.yaml), and the result is a git repository.

## Before you start

- Go, `git`, and the `pi` CLI logged in to a provider that serves the models in
  `swarm.yaml` (`pi --list-models haiku` should list them).
- The `engram` CLI, for the swarm's shared memory. If you do not have it, set
  `memory: {engram: false}` in `swarm.yaml`. With it installed, every run that ends (done or failed)
  also leaves a summary in your own Engram, under the repository's name (the `--repo` repository, or
  the one you ran `swarm run` from): goal, outcome, cost, the coordinator's summary and where the
  result is. `memory: {summary: off}` turns that off.
- Optional: a Telegram bot, to be notified. See [Notifications](#notifications).

## Your first run

```bash
go build -o company ./cmd/company          # from the repository root
./company swarm run examples/swarm/swarm.yaml \
  --goal "Build a Python CLI in tempconv/ that converts temperatures between C, F and K, with unit tests and a README."
```

The terminal shows the swarm working. It stops when the coordinator has a plan:

```
t1 planned for engineer: Implement the converter and its tests — owns tempconv/tempconv.py, tempconv/test_tempconv.py
t2 planned for writer: Write the README (after t1) — owns tempconv/README.md
PLAN of 2 tasks awaits you: `company swarm approve` or `company swarm reject "<reason>"`
```

Answer from a second terminal, in the same directory:

```bash
./company swarm approve
# or, to send the coordinator back to plan again:
./company swarm reject "Add a QA task that runs the CLI, and put a review panel on the code."
```

When it finishes, the last lines give the status, the cost and where the result is:

```
swarm swarm-20261207-101500: done — 5 tasks, $0.29
result: /…/.swarm/runs/20261207-101500/workspace/repo
```

`--yes` skips the plan approval. `--goal-file FILE` reads a long goal from a file.

## Work on an existing repository

By default a swarm starts in an empty repository. To change code you already have, start it from
a copy of your repository:

```bash
./company swarm run examples/swarm/swarm.yaml --repo ~/code/my-app \
  --goal "Add a --json flag to the export command, with tests."
# --ref v1.2 starts from a branch, tag or commit instead of HEAD
# --branch fix/export-crash fixes the delivery branch's name yourself
```

- The workspace is a local clone of the repository at `--ref` (default `HEAD`). Uncommitted
  changes are not copied: the run warns you, and the swarm only sees what is committed.
- The coordinator is told the workspace already holds your code, sees its file list, and names the
  branch the result will be delivered on (`feat/<slug>` or `fix/<slug>`). You see that name with the
  plan, before approving it. `--branch` overrides it.
- When the run ends **done**, the result is copied into your repository as a **local branch** with
  the swarm's full history. Your checked-out branch, working tree and remotes are not touched, and
  nothing is pushed: review it with `git log feat/<slug>` and open the PR yourself. A name that is
  taken gets `-2`, `-3`...
- A run that ends failed or canceled is not delivered on its own. To keep what exists anyway:
  `./company swarm deliver --run .swarm/runs/<name> [--branch fix/partial]`.
- The clone has no remote, so no agent can push to your repository, and the sandbox (below) keeps
  agents from even seeing your repository: they only see their own task's folder.
- `--repo` needs `workspace: git` (the default).

### Review a change (a pull request)

To have the swarm judge a branch instead of building on it, give the base it will merge into:

```bash
./company swarm run examples/swarm/audit.yaml --repo ~/code/my-app \
  --ref origin/feature/x --base origin/main --branch fix/audit-feature-x \
  --goal-file examples/swarm/audit-goal.md
```

- `--ref` is the branch under review, `--base` the one it merges into. The base resolves to their
  merge base, what `git diff main...feature/x` compares against; a base with no change to review stops
  the run at start.
- Every agent is told the change under review, as `git diff <merge base> <commit>` with full shas. Every
  planning turn (the coordinator and any lead) also gets the list of changed files, because planners
  can only read.
- The workspace is still a clone with your code, and what the swarm writes (reports) is delivered as a
  local branch on top of `--ref`, like any seeded run.
- Use remote-tracking refs (`origin/...`) after a `git fetch` when your local branches may be behind.

[audit.yaml](audit.yaml) and [audit-goal.md](audit-goal.md) are a ready security audit: one
`security-lead` per angle, several independent `security-auditor`s each, and a consolidated report.

## While it runs

### From the browser

```bash
./company dashboard --open        # http://127.0.0.1:7777, every run under ./.swarm/runs
```

It prints a URL with a token; open that one (the token becomes a cookie and leaves the address
bar). The dashboard shows every run, live or finished:

- **Runs**: state, goal, cost, active time, and how many decisions wait for you.
- **Inbox**: every plan, risky action and budget pause waiting for you, across runs, with the
  buttons to answer them.
- **A run**: the budget bars, the task tree, the selected task's brief, summary, owned paths and
  the transcript of each turn (what the agent said and which tools it ran), and the timeline.
  Pause, resume, extend the budget, wrap up, kill a task, note a task, message the coordinator
  or broadcast from there.

It reads each run's `events.jsonl`, so a finished or crashed run still shows; actions need the
run to be live (an interrupted run shows the `resume` command to copy). Pick English or Spanish
in the header; the browser's language is the default. `--runs DIR` (repeatable) adds other
run directories; a `swarm run` started while the dashboard is up prints a link to its page.

### From the terminal

Every command below reaches the last swarm started from the current directory; add `--run DIR`
to reach another one.

| You want to | Run |
|-------------|-----|
| See the task tree, what is waiting and the cost | `company swarm status` |
| Follow the log | `company swarm events -f` |
| Answer a risky action a task is parked on | `company swarm verdict <task> approve` (or `reject`) |
| Continue after a budget pause | `company swarm budget --usd 5` or `--wall 30m` |
| Finish with what exists instead of paying more | `company swarm wrapup` |
| Stop new turns for a while | `company swarm pause` / `unpause` |
| Stop a task and everything under it | `company swarm kill <task>` |
| Tell a task something | `company swarm note <task> "use sqlite"` |
| Tell every task something | `company swarm broadcast "freeze at 5pm"` |

A note is read when its task next runs a turn. A task that is already running sees it only if it
runs again.

## If it stops

Ctrl-C, a crash or a reboot lose nothing: the swarm is rebuilt from its log.

```bash
./company swarm resume            # the last run, or: --run .swarm/runs/<name>
```

Finished tasks are not redone. A turn that was running when the process died runs again.

## What a run leaves on disk

```
.swarm/runs/<name>/
  events.jsonl      every event, in order: the source of truth
  workspace/repo/   the result: one merge per finished task
  workspace/wt/     one git worktree per task, kept for inspection
  turns/            one transcript per turn (<task>-<turn>.jsonl), secrets masked
  framework.log     MCP requests, for debugging a tool call
  engram/           the swarm's shared memory
  run.json          config path and goal, read by `resume`
```

## Configure it

[swarm.yaml](swarm.yaml) is commented line by line. The settings you will touch first:

- **`tiers`**: which provider and model run the roles of each tier. A role names its tier.
- **`limits.max_usd`** and **`limits.wall`**: reaching either pauses the swarm and asks you.
- **`limits.concurrency`**: agent turns running at once.
- **`plan_approval`**: `false` to never wait for you on the plan.
- **`workspace`**: `git` (default) or `shared`, one directory for everyone and no isolation.

## Add a role

Create `agents/<name>.md`. The coordinator can staff it on the next run; it chooses roles by
their `description`.

```markdown
---
name: data-analyst
description: "Analyzes a CSV dataset with Python and reports findings with the numbers behind them."
tier: cheap
---
You are a data analyst. …the system prompt of the role…
```

| Frontmatter | Meaning |
|-------------|---------|
| `name`, `description`, `tier` | Required. Quote a description that contains `: `. |
| `can_delegate: true` | A lead: it creates tasks instead of doing the work, and only gets read access. |
| `reviewer: true` | A review-panel role: named in `review_by`, never given a task of its own. |
| `allowed_actions: [<action>]` | Actions from `risk_policy` this role may ask for (the example library grants none). |
| `mcp_servers` | The role's own stdio MCP servers (pi only): `name: {command, args}`. |
| `max_turns` | Overrides `limits.max_turns_per_task` for this role. |

## The sandbox

Every agent turn runs inside a [bubblewrap](https://github.com/containers/bubblewrap) sandbox. It
is on by default and the swarm does not start without it (`apt install bubblewrap`).

What a turn sees:

| Visible | How |
|---------|-----|
| Its task's folder (worktree) | writable; read-only for coordinators, leads and reviewers |
| `/tmp` | its own, `<run>/sandbox/tmp/<task>`, kept across the task's turns |
| `$HOME` | a fake one, `<run>/sandbox/home`, shared by the run (caches go there) |
| The system (`/usr`, `/etc`), the agent CLI's installation | read-only |
| The run's role prompts, the repository's `.git` (for `git log/diff`) | read-only |
| The run's memory (Engram), the CLI's private config (below) | writable |

Everything else does not exist inside: your home directory (`~/.ssh`, other repositories), the
source repository of a `--repo` run, the run's event log and transcripts, other tasks' folders,
the control file, your `/tmp`. Agents see only their own processes, and only an allowlist of
environment variables (PATH, locale, TERM, the framework's own): tokens in your environment are
not passed.

**Credentials.** The CLI still needs to log in, so each run gets a private config directory per
provider (`<run>/sandbox/pi-agent`, `<run>/sandbox/claude`) with a copy of your credential. When the
CLI refreshes its token inside, the framework copies the new one back to your real config after the
turn (only if it is still valid JSON with the same accounts). Your real `~/.pi/agent` or `~/.claude`
is never writable inside, so an agent cannot plant an extension or a hook that would run the next
time you use the CLI. The agent can read the run's copy of the credential: the CLI is its parent.

**Opening it up**, in `swarm.yaml`:

```yaml
sandbox:
  read: [~/datasets]          # extra paths every turn may read
  write: [~/swarm-output]     # extra paths every turn may write
  env: [OPENAI_API_KEY]       # extra environment variables to pass
```

A role can also pass variables with `env: [NAME]` in its frontmatter; its `mcp_servers` commands are
mounted automatically. `sandbox: off` runs agents unconfined, as you, and says so at every start.

**Secrets inside the workspace.** The sandbox decides what an agent can reach, not what it reads
there: a credential in a file of the workspace (a config file of a `--repo` run) reaches the model as
text. pi agents run without your own pi extensions (`-ne`), so a redaction extension must be named
explicitly. With a `tool_result` redaction extension such as `pi-redact`, the model and the
transcripts only see `<REDACTED:...>`:

```yaml
tiers:
  cheap: {provider: pi, model: anthropic/claude-haiku-4-5, extensions: [~/.pi/agent/extensions/pi-redact]}
sandbox:
  read: [~/.config/pi-redact]   # its known-secret hashes (hashes, not secrets)
```

The framework also masks transcripts on its own (credential shapes, credential-named variables), but
that happens after the model already saw the text.

**Limits.** The network is not restricted (the agents need the model API and the framework's local
MCP endpoint). The sandbox supports the pi and claude providers; opencode needs `sandbox: off`. The
names of the directories on the way to a mounted folder are visible (`ls` of a parent shows the
mount point), never their contents.

## Notifications

To have the framework message you on Telegram, add the gateway and choose the moments:

```yaml
gateways:
  telegram:
    token_env: TELEGRAM_BOT_TOKEN
    recipient_env: TELEGRAM_OWNER_ID
notify:
  on: [plan, approval, budget, done, failed]     # also: task_failed
```

Put the two variables in the environment or in a `.env` file, in the directory you run from or
next to `swarm.yaml`. Keep that file private (`chmod 600 .env`). Each message carries the command
to run when a decision is waiting.

## When something goes wrong

| You see | It means |
|---------|----------|
| `role "x" uses tier "y", which swarm.yaml does not declare` | Add the tier to `tiers`, or fix the role. |
| `role "x" lists allowed action "y", which risk_policy does not declare` | Declare the action in `risk_policy`: undeclared actions are denied. |
| `tier "x" model probe failed` | pi cannot reach that model: check `pi --list-models`. |
| `plan refused: two tasks would own …` | The coordinator proposed overlapping work; it is told why and plans again on its own. |
| `changed paths it does not own; discarded: …` | A task wrote outside its paths. Those files are gone and its parent was told. |
| `PAUSED (budget)` | A limit was reached. `budget` to continue, `wrapup` to close. |
| `the swarm is not reachable (is it running?)` | Nothing is running in that run directory: `company swarm resume`. |
