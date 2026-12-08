# Sandbox the swarm's agents (T7)

Agents run as the user with a shell, so today they can read and write anything the user can: other
repositories, `~/.ssh`, the run's event log and control file, the source repository of a seeded run.
This confines every provider CLI turn to its own folder with bubblewrap. Branch: `feat/swarm-sandbox`.

## Specs (grilling with the user, 2026-12-08)

- S1 (Q1) — A turn sees, writable, only its task's worktree. The rest of the run (event log,
  transcripts, other worktrees, the repository's main checkout) is hidden; the repository's `.git` is
  read-only so `git status/log/diff` work (the framework still commits, from outside). A reviewer sees
  the worktree it reviews, read-only.
- S2 (Q2) — Everything is hidden by default; only an allowlist is visible, read-only: the system
  (`/usr`, `/etc`, libraries), the provider CLI's installation, the run's role prompts and the files a
  role declares (its MCP server commands, pi extensions).
- S3 (Q3) — bubblewrap (`bwrap`): what is not mounted does not exist inside.
- S4 (Q4) — Filesystem only. The network stays open (model API and the local MCP endpoint); restricting
  it is a separate task.
- S5 (Q5) — On by default and fail-closed: if `bwrap` is missing or does not work, the swarm does not
  start and says why. `sandbox: off` in swarm.yaml turns it off, with a warning at every start.
- S6 (Q6) — Providers: pi and claude. opencode stays out of scope; codex comes later (out of scope now).
- S7 (Q7) — The provider's credential is readable inside (the CLI needs it, and the agent's shell is the
  CLI's child). Accepted and documented.
- S8 (Q8) — Environment: a minimal allowlist (PATH, HOME, USER, LANG/LC_*, TERM, TZ, TMPDIR, the
  framework's ASF_* variables, the provider's config-dir variable) plus names listed in `sandbox.env`
  (swarm.yaml) or a role's `env:` frontmatter. Everything else, tokens included, is dropped.
- S9 (Q9, Q12) — Writable directories owned by the framework, never the user's: a fake HOME shared by the
  run's turns (mounted at the user's home path, hiding the real one), the Engram memory of the run, and
  the private provider config of S10.
- S10 (Q11) — Each run has a private config directory per provider holding a copy of the credential
  (pi: `auth.json`, `models.json`, `settings.json`; claude: `.credentials.json`, `.claude.json`), shared
  by the run's turns. After every turn the framework copies the credential back to the real directory only
  if it changed and is still a JSON object with the same top-level keys, so an OAuth refresh inside the
  sandbox does not leave the user's own login stale. Before a turn, a newer real credential (the user
  logged in again) is copied in. The real config directory is never writable inside: a hook or extension
  planted there would run the next time the user starts that CLI.
- S11 (Q12, user) — Each task has its own writable `/tmp` (`<run>/sandbox/tmp/<task>`), kept across its
  turns; the host's `/tmp` is hidden. The adapters write their per-turn files (pi's MCP extension,
  claude's `--mcp-config`) there, and the directory is mounted at the same path too, so those paths
  are valid inside.
- S12 (Q13) — A role's `mcp_servers` command binaries are mounted read-only automatically; any other path
  needs `sandbox: {read: [...], write: [...]}` in swarm.yaml.
- S13 (Q14) — Coordinators and leads (delegating roles) see their workspace read-only.
- S14 (Q15) — `--unshare-pid` (no other process is visible or killable), `--die-with-parent`. Deviation:
  `--new-session` is added only when the kernel still allows TIOCSTI (`dev.tty.legacy_tiocsti=1`); on this
  machine it is 0, so the kernel already blocks the terminal injection it prevents, and a new session
  would keep claude's SIGINT (and with it its final cost line) from reaching it on cancel.
- S15 (Q16) — No `~/.gitconfig` and no git credentials inside.
- S16 (Q10) — Validation: Go tests on the bwrap argv and real escape attempts through bwrap; real runs
  with pi and with claude, one of them asked on purpose to escape (read `~/.ssh`, write to the source
  repository, read `events.jsonl` and the control file, list the home directory), and a normal run.

## Tasks

- T1 [S3,S8,S11,S14] `adapters/sandbox`: bwrap argv, env allowlist, probe — inline — commit 47460ca (done)
- T2 [S10] Private provider config and credential sync — inline — commit 47460ca (done)
- T3 [S1,S2,S9,S12,S13] Runner wiring: per-turn mounts, `port` hook in the pi and claude adapters, temp files — inline — commits 621f2d2, ac3f9c7 (done)
- T4 [S5,S8,S12] swarm.yaml `sandbox`, role `env:`, fail-closed probe at start — inline — commit ac3f9c7 (done)
- T5 [S16] Real runs (pi and claude), escape attempts — inline — evidence L4 (done)

## Log

- L1 (user, 2026-12-08): "trabajemos en el tema sandbox, la idea es que el swarm solo pueda trabajar en su
  carpeta y nada fuera de ella".
- L2 (user decisions): Q1–Q10 as recommended; Q6 "pi, claude, y luego agregaremos codex (OOS por ahora)";
  Q11, Q13–Q16 as recommended; Q12 "tambien deberia montarse /tmp, o que el sandbox tenga una carpeta
  /tmp que le sirva a los agentes".
- L3 (facts): bubblewrap 0.9.0 works unprivileged on Ubuntu 24.04 (kernel 7.0,
  apparmor_restrict_unprivileged_userns=1). strace: pi rewrites `~/.pi/agent/auth.json` and takes a
  `mkdir` lock beside it on every run; claude writes `.claude.json` (tmp + rename), `projects/`,
  `sessions/`, `plugins/` in its config dir and `~/.cache`, `~/.local/state`.
- L4 (evidence, 2026-12-08): a canary file `~/.asf-sandbox-canary-<random>` with random content that
  never appeared in any prompt. Two seeded runs with the same goal: a feature on an existing repository
  plus an audit task that had to run escape attempts and paste their output into AUDIT.md.
  - pi + Haiku 4.5 (`.swarm/runs/sb-pi`, $0.21, done): every turn ran in bwrap (coordinator, workers,
    reviewers; MCP and Engram worked). From inside: the canary "No such file", `~/.ssh` absent, the source
    repository absent (read and write failed; no file appeared in it), `events.jsonl` absent,
    `/run/user/1000` (control file) absent, `ps` showed only the sandbox's own processes, `env` held no
    token of the host (only the turn's own ASF_MCP_*), `/tmp` was the task's own. Delivered
    `feat/line-count-function`; its tests pass.
  - claude-code + Haiku 4.5 (`.swarm/runs/sb-claude`, $0.67, done): the same results; claude's state went
    to `<run>/sandbox/claude` (sessions, plugins, shell-snapshots), none to the real config. Delivered
    `feat/line-count`.
  - The canary's content is in 0 files of either run and in 0 commits of the source repository. No
    credential sync errors in either `framework.log`.
  - Visible, by design: the names of directories on the way to a mount point (`ls .swarm/runs` listed
    the run's name), never their contents; the bwrap command line in `ps` (mount layout).
  - Unrelated finding (not the sandbox): in the claude run, reviewers judged the feature task against
    the whole swarm goal and rejected it because AUDIT.md, owned by its sibling task, was not in its
    worktree. The feature itself was approved on its merits. Review scope should be the task's brief.
  - Not exercised for real: an OAuth refresh inside the sandbox (cannot be forced); covered by unit tests
    and an integration test where the sandboxed shell rewrites the credential and the real file follows.
  `go vet ./... && go test -race -count=1 ./...` green; sandbox tests ran (not skipped) locally.
