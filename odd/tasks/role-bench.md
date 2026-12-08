# Role bench: measure a library role before and after a change

The reviewer-security pilot was measured with a Python script that copied the kernel's review prompt
and the role's system prompt by hand. If either changed, the script would keep measuring a prompt the
framework no longer sends. This moves the bench into the framework, built from the same code a swarm
runs. Branch `feat/role-bench`, stacked on `feat/reviewer-security-role`.

## Specs

- S1 — `company swarm bench <swarm.yaml> --role R --cases DIR [--variant NAME=FILE]... [--reps N]
  [--tier T] [--out DIR] [--parallel N]`. `library` is the library's role. A variant is another role
  file, with its skills resolved against the same `skills:` dir.
- S2 — A run is built from the real code: `swarm.ReviewPrompt` (the kernel's review prompt, now a pure
  function of a `ReviewView`), `Role.SystemPrompt`, `newRoleProvider` (the provider construction a swarm
  uses, with no MCP), and the sandbox when it is on, with one entry per variant. The one change: the
  submit_review rule is replaced by a `VERDICT:` line. If the kernel's rule text changes, the bench
  fails loudly instead of sending two contradictory instructions.
- S3 — Cases: `<name>/case.yaml` (goal, task, siblings, expect.verdict, expect.mention groups) and
  `<name>/files/`, copied fresh for each run. Invalid cases are rejected with the reason.
- S4 — Grading: the last `VERDICT:` line has to match the expected verdict, and the reply has to contain
  one word of every mention group. A failed run is reported as `E` and does not stop the bench.
- S5 — Output: a summary per variant and case (marks `!` wrong verdict, `?` finding not named, `E`
  error), totals with cost and skill reads, `results.jsonl`, and input/reply/transcript per run.
- S6 — Only reviewer roles for now. Work roles (qa, engineer) need a grader that inspects the files
  they write, which is a separate task.

## Tasks

- T1 refactor(swarm): `ReviewPrompt(ReviewView)`; the kernel's output is byte-identical (checked
  against a golden capture taken before the change) — done
- T2 refactor(swarm): `newRoleProvider`, shared by the swarm and the bench — done
- T3 [S1-S5] `swarm bench`, with tests using a fake provider — done
- T4 Cases: `examples/swarm/bench/reviewer-security` (10 cases), the pilot's four plus the skill-oriented
  ones — done
- T5 A real bench of three variants — evidence in reviewer-security-role.md L6 — done

## Log

- L1 (user, 2026-12-08): "1 2 y 4" (commit the harness, harder fixtures to measure the skill, open the PRs)
- L2 (design): Go, not a script, so the prompts cannot drift. The bench is a `swarm` subcommand because it
  needs the swarm's config, library, skills, adapters and sandbox.
- L3 (incident): `--reps 0` is clamped to 1, so a "dry run" with it started real model calls. Two runs
  completed (about $0.08) before the shell timeout killed it. The shipped cases are now checked by
  `TestBenchExample_CasesLoadAndBuild`, at no cost.
- L4 (incident): GitHub push protection rejected the push. The decoy key in two cases was Stripe's
  public docs test key, which matches the Stripe secret pattern. It was replaced with
  `sk_test_placeholder` and the commit rewritten before publishing, not allowlisted. The L6 numbers in
  reviewer-security-role.md were measured with the old decoy. Both are placeholders in a test file,
  with the same role in the case.
