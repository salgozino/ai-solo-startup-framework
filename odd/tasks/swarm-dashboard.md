# Swarm dashboard

A web dashboard for swarms (P7 of `swarm-migration.md`, task T11), built into the same `company`
binary as the CLI. One long-lived `company dashboard` process shows every run, live or finished, and
lets the operator act on live ones without touching the CLI.

Merged 2026-12-07: #117 (control file) and #118 (dashboard), stacked on #116. Delivered as a stack of PRs:
`#116 feat/swarm` → `feat/swarm-control-runtime` (control file out of the run dir) → `feat/swarm-dashboard`.

## Specs (grilling with the user, 2026-12-07)

- S1 — Order (Q1): the dashboard is designed now; T10d (seeding a swarm from an existing repository)
  comes after. They barely touch: T10d only affects launching runs from the UI (not in v1), the
  result link (branch/PR instead of `<run>/workspace`) and grouping runs by source repo.
- S2 — Process (Q2, Q15): one `company dashboard` for every run. `--addr` defaults to
  `127.0.0.1:7777` and refuses non-loopback addresses without an explicit flag; `--runs` defaults to
  `./.swarm/runs` and is repeatable; prints the URL with its token on start; `--open` opens a browser.
  `company swarm run` prints the run's dashboard link when a dashboard is running.
- S3 — One binary, no build step (Q3): HTML + ES modules + CSS embedded with `go:embed`, at most one
  small vendored library. `go build ./cmd/company` builds everything; CI does not change.
- S4 — Controls in v1 (Q4, Q12): approve / reject with reason / risk verdict / extend budget / pause /
  unpause / kill a task / note / broadcast, all through the run's existing control API. "Message to the
  coordinator" is a `note`; its answers show in the timeline. A real chat is later.
- S5 — Security (Q5, Q14): loopback only; a random token per dashboard start, passed in the URL once and
  then held in an HttpOnly cookie; the token never enters the agents' environment. The per-run control
  file (address + token) leaves the run directory for `$XDG_RUNTIME_DIR/asf/runs/<hash of run path>.json`,
  mode 0600. Residual risk, documented: agents run as the same Linux user with `bash`, so no file-held
  secret is truly out of their reach; the real fix is sandboxing agents (separate task).
- S6 — Data flow (Q6, Q19, Q20): reads always come from `events.jsonl` (tailed while the run is live),
  so viewing never depends on the run's process; only actions go through the control API, and are
  disabled when the run is not live. The server replays the log with `core/swarm` `State.apply` (one
  owner of the state rules) and serves snapshots; SSE (`/api/swarms/{id}/events?after=<seq>`) pushes new
  events and the browser re-fetches the snapshot, debounced.
- S7 — Views in v1 (Q10, Q11): **Runs** (every run: status live/paused/finished/interrupted, goal, cost,
  duration, pending-approval badge); **Run** (header with goal, status, USD and wall-clock budget bars,
  active agents; task tree on the left with status, role, model, turns, cost per node; selected-task
  panel on the right with summary, brief, deps, owned paths, controls; timeline at the bottom filtered by
  the selection); **Inbox** (pending plans, risky actions, budget pauses across runs); **Timeline**
  (readable events, filterable by task and type).
- S8 — Not in v1 (Q8, Q13): no OTel export; the dashboard does not launch or resume runs (an
  interrupted run shows the `company swarm resume --run ...` command to copy).
- S9 — Transcripts, phase 2 of this PR (Q7, Q16): each turn writes `<run>/turns/<turn-id>.jsonl` (text,
  tool calls, truncated tool output) after secret redaction; `events.jsonl` keeps only a reference. Shown
  in the selected-task panel as agent detail.
- S10 — Separate package (Q9): new package; the old company UI (`ui/`) is untouched and goes with P9.
- S11 — Languages (Q17, Q18): English and Spanish. Default from `navigator.language` (`es*` → Spanish),
  an EN/ES switch in the header saved in `localStorage`, two embedded dictionaries with a key-parity
  test. Agent-produced text (goal, summaries, briefs) is never translated.
- S12 — Theme (Q24): light and dark, following `prefers-color-scheme`.
- S13 — PRs (Q21, Q25): the control-file move is its own small PR on top of #116; the dashboard is a
  single PR on top of it, so run discovery is written once against the new location.
- S14 — Done (Q23): Go tests for the server and projections; Playwright against a fake backend in both
  languages; a **real swarm driven entirely from the browser by the agent with Playwright** (approve the
  plan, reject with reason, pause/unpause, note, extend budget, watch it finish) without the CLI; evidence
  that the token is no longer in the run directory. The agent validates everything; the user tests only
  after all points are closed with evidence.

## Tasks

- T1 [S5,S13] Move the control file to `$XDG_RUNTIME_DIR/asf/runs/` (0600), CLI reads it there — inline — commit: "feat(swarm): keep the control token outside the run directory" on `feat/swarm-control-runtime` (done)
- T2 [S2,S3,S6] `company dashboard` server: run discovery, snapshot API via `State.apply`, SSE tail, token cookie — inline — commits 17ccac4, 9df68bb on `feat/swarm-dashboard` (done)
- T3 [S7,S11,S12] Views: Runs, Run (tree + detail + timeline), Timeline; i18n EN/ES; themes — inline — commits 52a823f, 65ef8b8 (done)
- T4 [S4,S7] Inbox and controls through the control API — inline — commits 9df68bb, 52a823f (done)
- T5 [S9] Per-turn transcripts with redaction, agent detail panel — inline — commits fdc13b1, 60f0040 (done)
- T6 [S14] Playwright suite (fake backend, both languages) and the real browser-driven swarm run — inline — commit 2d9e75f + evidence L5 (done)
- T7 Sandbox for agents (residual risk of S5) — done in `odd/tasks/swarm-sandbox.md`, PR #120 (with the sandbox on,
  agents cannot see the control file's directory at all)

Deviations and decisions taken while building:
- The transcript reference is the deterministic path `<run>/turns/<task>-<turn>.jsonl` (task and turn
  are in `turn.started`), not a new field in the event: the runner, not the kernel, writes the file.
- The fake backend for Playwright (`dashboard/e2e/fakeswarm`) runs the real dashboard server over real
  `core/swarm` kernels with scripted agents, rather than a fake HTTP API.
- `company swarm run` prints the run's dashboard link from `$XDG_RUNTIME_DIR/asf/dashboard.json`, which
  holds the address and pid only, never the token.
- Not done: OTel (S8, by decision), launching/resuming from the UI (S8), a real chat (S4), the sandbox
  (T7). Transcripts are recorded for pi and claude; opencode does not report steps.

## Log

- L1 (user, 2026-12-07): "Quiero qeu continuemos con nuestro proyecto swarm y empecemos a armar el
  dashboard. Hazme la session de grilling para las definiciones del mismo. Idealmente, me gustaria que
  todo quede buildeado en un solo binario, donde tengamos el cli y el dashboard (si es que eso es posible)".
- L2 (user decisions): Q1 questioned ("pq t10d modificaria el dashboard?"), answered: barely, proceed.
  Q2 "b, un solo dashboard para todos". Q17 "ingles y español". Q21 "dashboard es 1 solo PR apilado sobre
  el pr116. El mover control.json es un pr aparte". Q23 "todo lo haces vos usando playwright, toda la
  validacion es realizada por ti. yo lo hago una vez que vos cerraste todos los puntos". Q24 "si ambos".
  Everything else accepted as recommended; summary confirmed with "si".
- L3 (fact found during grilling): the control API already requires a per-run token, but it lives in
  `<run>/control.json`, inside the directory agents work under.
- L4 (evidence T1, real run `.swarm/runs/t1`, pi + Haiku 4.5, $0.06): at the plan gate the control file
  was `$XDG_RUNTIME_DIR/asf/runs/c77224c1531be432.json` (0600, directory 0700) holding the run path, address
  and pid; `<run>/control.json` did not exist; `grep -rlF <token>` over the run directory found 0 files;
  `company swarm status` and `approve` worked through the new file; after the swarm finished the file was
  gone and `status` answered "no swarm is running". `go vet ./... && go test -race -count=1 ./...` green.
- L5 (evidence T2–T6, real run `.swarm/runs/final`, pi + Haiku 4.5, $0.19, 2m18s active): a Playwright
  driver (`.swarm/evidence/real-run.mjs`, not in git; locale es-AR) signed in with the printed token, then
  only through the browser: saw the 2-task plan in the inbox, rejected it with a reason, approved the
  3-task re-plan, paused (banner "Pausado por el operador") and resumed, noted t3, messaged the
  coordinator, extended the budget by $1 when the $0.12 cost gate closed ($0.17 spent), and watched the
  run finish `done`; then read t3's turn transcript (20 entries: text, tool_call, tool_result) and opened
  the page in en-US/dark. The event log confirms each action (plan.rejected with the reason, operator
  pause/resume, 2 note.injected from operator, budget.extended +1, swarm.finished done). No browser
  errors. The deliverable passes its own 29 unit tests. No control.json in the run dir; the value of a
  credential-named variable of this shell appears in 0 run files; 14 masks in the transcripts.
  Two defects found by this run and fixed with regression tests: a second click on the selected task hid
  its detail (65ef8b8); `PWD` was treated as a secret and blanked every path (60f0040).
  Screenshots: `.swarm/evidence/0*.png`. Playwright suite: 11 specs x 2 languages, 22 passed.
- L6 (user, during the run): "no puedo ver el dashboard cuando vos lo tenes tomado? solo acepta 1 tab a la
  vez?" — it accepts any number of tabs and browsers; it needs the URL with the token printed at start.
