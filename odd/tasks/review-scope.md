# Scope reviews to the task's brief

Merged 2026-12-08 as PR #121 (1cfc030).

A reviewer judged a task against the whole swarm goal and rejected a correct feature because a file
owned by a sibling task was not in its worktree (claude run `sb-claude`, 2026-12-08, recorded in
`swarm-sandbox.md` L4). Branch: `fix/review-scope`.

## Specs

- S1 — Who asks for a review does not change: the coordinator or a lead sets `review_by` when it plans;
  when the task closes the kernel creates one review task per role. The framework builds the reviewer's
  prompt, and that prompt is what changes.
- S2 — The reviewer's prompt presents the swarm goal as context only, the task's brief as the acceptance
  criteria with the paths it owns, the sibling tasks with the paths they own as "other parts of the goal",
  the files the framework discarded (changed outside the task's paths, which its report may still claim),
  and a rule: judge against the brief only; never request changes for work the brief does not assign.

## Tasks

- T1 [S2] Review prompt and kernel tests — inline — commit "fix(swarm): scope a review to the brief of the task under review" (done)
- T2 Validation: controlled A/B on the real failing case, plus a real claude run — inline — evidence L3, L4 (done)

## Log

- L1 (user, 2026-12-08): "pero como se lanza la revision? no es el orchestador/lead que la pide?" — answer: yes,
  it asks for it when planning; the kernel launches it and builds the prompt, which showed the whole goal
  first with no notion of scope. User: "dale".
- L2 (design): siblings = work tasks with the same parent; the task under review is not listed; with no
  siblings the section is omitted.
- L3 (evidence, controlled A/B): the prompt reviewer t4 got in the failing run was rebuilt by replaying the
  archived event log (`.swarm/archive/sandbox-20261208/.swarm/runs/sb-claude`) up to its turn, once with
  master's template and once with the new one, and given to claude-haiku-4-5 with the reviewer-product role
  prompt, in a copy of t1's real worktree, 4 times each (verdict as a `VERDICT:` line, no MCP). Old template:
  4/4 `changes_requested`, each citing AUDIT.md as missing. New template (final, with the discarded-files
  line): 4/4 `approve`, AUDIT.md never asked for. The old reviewers were also reacting to t1's own report,
  which claimed AUDIT.md: t1 had written it outside its paths and the framework had discarded it, hence S2's
  discarded-files line.
- L4 (evidence, real runs, claude + Haiku, sandbox on, seeded): the same two-part goal shape (a feature and a
  sibling task owning AUDIT.md, both with a review panel) with the fixed binary: both reviews approved, done,
  $0.27. A control run with master's binary in parallel also approved both: the original failure is not
  deterministic, which is why L3 is the deciding evidence.
