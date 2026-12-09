# Review a branch against its base: `--base` and the security-audit roles

A seeded swarm sees a repository at one commit, so it cannot tell what a pull request changed. To audit a
PR ("review feature/x of ~/code/app against main") the swarm needs the base, and the library needs
roles that audit instead of build. Branch: `feat/swarm-review-base`.

## Specs (user request 2026-12-09)

- S1 — `company swarm run ... --repo PATH --ref TARGET --base BASE`. `--base` needs `--repo`. It resolves to
  the merge base of BASE and the seeded commit (what `git diff BASE...TARGET` compares against). A BASE that
  is not a commit, has no common history with TARGET, or leaves no change, fails at start naming `--base`.
- S2 — The seed records `base` (what the human asked for) and `base_commit` (the merge base). The merge base
  is an ancestor of the seeded commit, so it is already in the clone; no ref is added.
- S3 — Every turn of a run with a base is told the change under review: `git diff <merge base> <seeded commit>`
  and `git log`, with full shas (the workspace's HEAD moves as tasks commit).
- S4 — Delegators only `read` on pi, so every planning turn (root and leads) lists the files changed between
  the merge base and the seeded commit (name-status, capped). The full file list stays root-only.
- S5 — Library: `security-lead` (delegates one angle to several independent `security-auditor`s and has a writer
  consolidate) and `security-auditor` (audits the diff for one angle, report only). Tiers: auditor on
  `anthropic/claude-opus-5-5`, lead on `anthropic/claude-fable-5-2`.
- S6 — `examples/swarm/audit-goal.md` is the reference goal; `examples/swarm/audit.yaml` the config for audits.

## Tasks

- T1 [S1, S2] gitworkspace: `ResolveBase`, `Changed` — inline — commit eb380df (done)
- T2 [S3, S4] core/swarm: base in the seed prompt rules, changed files for planning turns — inline — commit eb380df (done)
- T3 [S1] CLI `--base`, wiring — inline — commit eb380df (done)
- T4 [S5, S6] roles, tiers, audit.yaml, audit-goal.md, docs — inline — commit 6f95dbc (done)
- T5 Real run: audit of a feature branch of a private repository against its integration branch, `max_usd: 30` — evidence L2 (done)
- T6 Lead and goal forbid review panels (seen in L2) — inline — commit a138309 (done)

## Log

- L1 (user, 2026-12-09): "crea los 2 roles, sin bench por ahora ... deja escrito el audit-goal.md ... opus5-5
  para los sec auditors y fable 5.2 para el lead ... algo que nos permita pasarle el baseRef y el branchTarget
  ... dispara una review de ese branch, tope de consumo en 30Usd".
- L2 (evidence, real run on a private repository, pi, $27.69, 21m44s): `--repo <repo> --ref
  origin/<feature> --base origin/<integration>` (local branches were behind origin) printed the merge base.
  The coordinator (Fable 5.2) planned 5 security-leads + a final writer; its first plan put reviewer-evidence and
  reviewer-security on the report, rejected by hand. Each lead (Fable 5.2) staffed 3 independent security-auditors
  (Opus 5.5) + a consolidating writer (Sonnet 5.5): 15 auditors, 5 FINDINGS.md. Two leads put reviewer-evidence on
  their consolidation; after a broadcast ("claims cite path:line, check the code"), both reviewers checked three
  claims with `git show` and approved. The budget paused at $27.55 (10% reserve) before the final writer; `wrapup`
  canceled it, the coordinator closed with an honest summary (no REPORT.md). Delivered a `fix/...` branch into
  the source repository, local only. Findings are not recorded here: the audited repository is private. Budget lesson:
  5x3 Opus auditors on ~1.9k lines of production code fill $30; leave room for the final report.
- L3 (correction of L2): the broadcast did NOT reach the two reviewer-evidence tasks. A broadcast reaches only the
  tasks that exist when it is sent (27 `note.injected`, t0..t32); t33 and t34 were created later and checked the
  claims with `git show` on their own. Final report: a second run seeded from the delivered branch, one
  writer, $0.72, delivered as another local branch; its table matches the findings of the five
  FINDINGS.md (ids and severities checked by hand), anchors untested.
