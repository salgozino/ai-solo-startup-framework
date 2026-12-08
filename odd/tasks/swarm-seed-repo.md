# Seed a swarm from an existing repository (T10d)

Merged 2026-12-07 as PR #119 (12e2ba4).

Until now a swarm always started in an empty repository, so goals like "add a feature to this app"
could not be done (seen in the user's first run). This lets a run start from a copy of an existing
repository and delivers the result back to it as a local branch. Branch: `feat/swarm-seed-repo`.

## Specs (grilling with the user, 2026-12-07)

- S1 (Q1) — `company swarm run <swarm.yaml> --goal ... --repo <path> [--ref <ref>] [--branch <name>]`.
  `--ref` defaults to the repository's `HEAD`. Without `--repo` nothing changes (empty repository).
  The current directory is never used implicitly. A path inside a repository resolves to its top level.
- S2 (Q2) — The workspace repository is a local clone (`git clone --local`) of the source in
  `<run>/workspace/repo`, on branch `main` at the seeded commit. The clone's `origin` remote is
  removed so no agent can push into the source. The source is not touched until delivery.
- S3 (Q3) — A source with uncommitted changes is accepted with a warning: only the commit at `--ref`
  is seeded; the warning says the work in progress is not visible to the swarm.
- S4 (Q4, Q10–Q13, Q15) — Delivery: when the run ends `done`, the clone's `main` is fetched into the
  source as a **local** branch, never pushed, never touching the checked-out branch, with the swarm's
  full history (per-turn commits and per-task merges). Name: `--branch` if given; otherwise the one the
  coordinator proposes with its plan (`create_tasks` field `branch`); otherwise `feat/swarm-<run>`.
  Only `feat/<slug>` or `fix/<slug>`, slug `^[a-z0-9][a-z0-9-]{1,48}$`; an invalid `--branch` fails at
  start, an invalid proposal is ignored (with a note to the coordinator). An existing branch is never
  overwritten: `-2`, `-3`... A `failed` or `canceled` run is not delivered automatically.
- S5 (Q14) — `company swarm deliver [--run DIR] [--branch NAME]` delivers by hand (a failed run, or again
  under another name). It refuses a live run.
- S6 (Q5) — Every work turn of a seeded run gets a rule: work only inside the workspace (a copy of
  `<repo>` at `<ref>`); never read or change the original repository. Not enforced: that is T7 (sandbox).
- S7 (Q6) — The coordinator's planning turn says the workspace already holds the repository's code,
  lists its files (`git ls-files`, capped), asks it to plan changes to the existing code and to name
  the delivery branch. Delegators on pi only have `read`, so the list is how they see the tree.
- S8 (Q7) — In a seeded repository the build-leftover ignores go to `.git/info/exclude`, not into a
  commit, so the delivered branch carries only the agents' work.
- S9 (Q8) — The dashboard shows the source repository, ref and seeded commit, the branch (proposed or
  fixed) on the plan card and the run header, and the delivered branch.
- S10 (Q16) — `--repo` requires `workspace: git`; with `shared` it fails at start.
- S11 (Q9) — Validation: Go tests (seed, dirty warning, origin removed, exclude, delivery and suffixes,
  checked-out branch untouched, resume does not re-seed, deliver command), plus a real Haiku run on a
  small throwaway repository with a "change this existing code" goal.

## Tasks

- T1 [S2,S3,S4,S8] `adapters/gitworkspace`: seeded clone and delivery — inline — commit 1a850cd (done)
- T2 [S4,S6,S7,S9] `core/swarm`: seed and branch in config, events, state, prompt; `create_tasks.branch` — inline — commit dea348d (done)
- T3 [S1,S4,S5,S10] CLI: `--repo/--ref/--branch`, delivery at the end, `swarm deliver`, resume — inline — commit 7f6bc5d (done)
- T4 [S9] Dashboard: seed, branch and delivery in the run header, plan card and timeline — inline — commit 7e04c0f (done)
- T5 [S11] Real run on a throwaway repository — inline — evidence L3 (done)

## Log

- L1 (user, 2026-12-07): "borra todos los locales. trae el nuevo master asi estamos al dia, y lanza el fix de t10d".
- L2 (user decisions): Q1–Q9 as recommended except Q4: "rama local pero con nombre feat/<nombre> o
  fix/<nombre>". Q10: "que lo defina el agente directamente, si lo pasamos manda eso, pero en general lo
  va a definir el agente". Q11–Q16 as recommended.
- L3 (evidence, real run `.swarm/runs/t10d`, pi + Haiku 4.5, $0.19, 2m58s): source = a throwaway Python
  repo (`textstats.py` + tests, 2 commits on `main`, an untracked `NOTES.md`). `swarm run --repo` printed
  the seed (`HEAD`, 6375e12fce70) and the uncommitted-changes warning. The coordinator read `textstats.py`
  and `test_textstats.py` inside its clone (`<run>/workspace/repo`, never the source), planned changes to
  those existing files ("Keep all existing word_count behavior and tests unchanged ... textstats.py
  (modified)") and named `feat/add-lines-option` through `create_tasks.branch`. Approved from the CLI; the
  run ended done and delivered `feat/add-lines-option` into the source: based on the seeded commit, 4
  commits (per task + merges), +154/-2 over 3 files. In the source `main` did not move, `NOTES.md` was
  untouched and there was still no remote. The delivered code's 7 tests pass. The dashboard showed the
  seed, the dirty note, the branch "named by the coordinator" and the delivery.
  Outside the framework, about the agents' work: `--lines` prints only the line count, and counts a
  trailing newline as one more line (`"a b\nc\n"` -> 3); QA and the reviewer approved it. A model-quality
  observation, not a delivery defect.
  `go vet ./... && go test -race -count=1 ./...` green; Playwright 12 specs x 2 languages, 24 passed.
