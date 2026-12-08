# Bench worker roles, and specialist engineer and qa roles

Extends the role bench (`role-bench.md`) from reviewers, which are graded on a verdict, to workers,
which are graded by checks on the files they leave. With it, the `engineer` and `qa` stubs were rewritten
as specialists and measured. Branch `feat/role-bench-work`, stacked on `feat/role-bench`.

## Specs

- S1 — `swarm.WorkPrompt(TurnView)`: the kernel's work-turn prompt as a pure function. The kernel output is
  unchanged: every prompt the core/swarm and cmd/company suites generate (482 work prompts) matched the
  union of 3 runs before the change, after normalizing the agent and task numbers that concurrent tests
  assign in a different order.
- S2 — A work case has `expect.checks` (name, run, optional timeout), an optional `hidden/` and optional
  `deps`. The role decides the case kind: a reviewer needs verdict cases, a worker needs check cases, and a
  mismatch is an error.
- S3 — A work run uses the kernel's work prompt (complete_task replaced by a closing summary) and
  `swarm.TaskLine` for the deps. Paths outside `owns` are discarded as in a swarm and reported (`+u`).
  `hidden/` is copied to the workspace only after the turn. Checks run in the role's sandbox.
- S4 — `--regrade DIR` grades the saved runs again with the current cases, with no turns.
- S5 — Every shipped work case has `reference/`. `TestBenchExample_WorkCasesAreValid` requires its checks
  to fail on `files/` and pass on `files/` plus `reference/`.
- S6 — `examples/swarm/agents/engineer.md` and `qa.md` rewritten (process only, structure from gentle-ai's
  worker and verify agents), with 6 engineer and 5 qa cases.

## Tasks

- T1 refactor(swarm): WorkPrompt — done
- T2 feat(swarm): work cases, checks, discard, sandboxed checks — done
- T3 feat(swarm): --regrade — done
- T4 cases + validity test — done
- T5 roles + A/B — done (L3-L6)

## Log

- L1 (user, 2026-12-08): "dale, vamos por engineer y qa"
- L2 (incident): two benches run at once, each with a private copy of the pi credential, refreshed the
  OAuth token concurrently. The second one got `invalid_grant`. The user's login survived, because the
  credential that was synced back was the valid one. Run one bench at a time. Within one bench, all turns
  share one copy.
- L3 (evidence, engineer, Haiku 4.5, sandbox on, 6 cases x 3 reps): first round, new role 12/18 and old
  stub 13/18. All 6 failures of the new role, and 4 of the stub's 5, were defects in the cases: hidden tests
  asserting rules the brief never stated (`"1.h"` invalid; `--json` after the file name) and a check that
  required a test line verbatim, which failed a run that strengthened the test. After fixing the cases (the
  durations and money runs regraded, the json case re-run because its brief changed): **new 18/18, old
  17/18** (the stub's own JS test failed once).
- L4 (evidence, qa, 5 cases x 3 reps): first round, new 11/15 and old 12/15. Every failure was the grader:
  `## QA VERDICT: PASS` instead of the bare line, and a status 4 lines below its heading. With
  `acverdict.sh` reading to the next criterion and a verdict check that ignores Markdown decoration,
  regraded: **new 15/15, old 15/15**.
- L5 (finding): on these cases Haiku 4.5 hits the ceiling with either prompt, so the bench cannot tell the
  roles apart on correctness. The secondary metrics went against the new roles: about 30% more cost
  ($2.81 vs $2.16 over 36 runs), and unowned scratch files left in 13 of 36 runs vs 7. Cases that separate
  the roles need what small tasks lack: a larger codebase where reuse matters, an ambiguous brief, the
  turn limit, an existing suite that breaks far from the change.
- L6 (fix, measured): both roles now keep scratch files under /tmp. Re-run of the new qa: unowned files
  dropped from 11 of 15 runs to 1 of 15, still 15/15 correct ($0.98). The engineer rule is the same
  sentence and was not re-measured.
