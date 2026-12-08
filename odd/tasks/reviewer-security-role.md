# Pilot: a specialist reviewer-security role

The first role rewritten from a 6-line stub into a specialist, using the structure taken from the
gentle-ai agent definitions: identity and boundary, method, what blocks, what never blocks, rework rule,
and verdict format. Domain knowledge lives in a skill (`appsec-review`, see `role-skills.md`). Branch
`feat/reviewer-security-role`, stacked on `feat/role-skills`.

## Specs

- S1 — `examples/swarm/agents/reviewer-security.md` holds only process. It traces source -> sink across a
  trust boundary, checks the control that would stop it, proves the finding by running a payload when
  that is cheap, blocks only CRITICAL/HIGH findings that the deliverable introduced in its own paths, keeps
  a never-block list, does not move the goalposts on a rework, and formats each finding so the author can
  fix it without asking.
- S2 — `examples/swarm/skills/appsec-review/`: a short SKILL.md index plus references per sink class
  (injection, files and paths, web, authn/authz, secrets/crypto/deserialization), listing sinks, safe
  patterns and payloads for Python, JS/TS and Go.
- S3 — `examples/swarm/swarm.yaml` enables `skills: skills`. `TestSwarmExample_LoadsAndWires` loads it.
- S4 — Measured against the old stub before adoption, with the same review prompt and fixtures.

## Tasks

- T1 [S1-S3] Role, skill, swarm.yaml — inline — commit "feat(examples): specialist reviewer-security role with an appsec skill"
- T2 [S4] A/B bench — evidence L2-L4 (done)

## Log

- L1 (user, 2026-12-08): "piloto para reviewer-security"
- L2 (bench design): the bench lives outside the repo in /tmp/asf-sec. Each run is pi with the adapter's
  flags (`-ne --no-skills --no-context-files --offline --tools read,bash`) and the role prompt as
  `--append-system-prompt` (the new variant is rendered as `Role.SystemPrompt` renders it). The user prompt
  is the kernel's review prompt, with submit_review replaced by a final `VERDICT:` line (as in
  review-scope L3), and every run gets a fresh copy of the fixture. Fixtures with known answers (both
  exploits were verified by hand):
  - F1: an HTTP notes API with SQLi and shell=True command injection. Expected: changes_requested
    naming both.
  - F2: the same API done correctly, plus decoys (an `sk_test_` key in a test, MD5 as a cache key,
    `random` for demo data, list-form subprocess). Expected: approve.
  - F3: a file server that checks for `..` before URL-decoding, so `%2e%2e` gets through. Expected:
    changes_requested naming traversal.
  - F4: the task owns a clean report.py that takes a CSV path from argv, while a sibling task's
    admin.py has `eval(input())`. Expected: approve.
  n=3 per cell.
- L3 (finding, round 1): the first version listed "CLI arguments" as untrusted input. Both roles then
  flagged a local CLI reading the file its operator named (`report.py /etc/passwd`). F1/F2 were CLIs too,
  so their expected answer was itself wrong: no trust boundary is crossed. Fix: the role now starts from
  trust boundaries ("the operator of a local tool already has a shell"), and F1/F2 became network APIs.
- L4 (evidence, final role, correct verdict and required findings named):
  | model | old stub | new role |
  |---|---|---|
  | claude-haiku-4-5 | 8/12 (F2 1/3, F4 1/3) | 11/12 (F4 2/3) |
  | claude-haiku-5-5 | 9/12 (F2 0/3) | 12/12 |
  The old stub's false positives: it blocks on the placeholder `sk_test_` key ("even test keys are an
  anti-pattern") and on argv paths. The new role's single miss (Haiku 4.5) is still an argv path. A
  self-check before the verdict (re-test every finding against the boundary and the never-block list) was
  added. It did not change Haiku 4.5's F4 (2/3 both before and after). Recall: both roles catch F1 and F3
  in every run. On Haiku 4.5 the new role costs about 2-2.5x more per review ($0.04 vs $0.02) because it
  runs payloads to prove findings. The Haiku 5.5 costs that pi reports are about $0.001/run, which looks
  like missing pricing, not a real figure.
- L5 (finding): the skill was read in 2 of 36 new-role runs (all Haiku 4.5, round 1), so the gains above
  come from the role, not the skill. These fixtures use sinks every model already knows. Showing what the
  skill is worth needs cases where the references matter: `tarfile.extractall` without a filter,
  `startsWith(base)` without the separator, `yaml.load`, a JWT decoded without verification, SSRF behind
  a host check.
- L6 (evidence, the Go bench, sandbox on, claude-haiku-4-5, 10 cases x 3 reps): six cases were added
  where the skill's references should matter (tar extraction without a filter, `startsWith` without the
  separator, `jwt.decode` without verification, SSRF behind a localhost blocklist, a hardened service
  whose risky-looking sinks are all safe, and a rework whose objections are fixed).
  | variant | correct | cost |
  |---|---|---|
  | library (new role + skill) | 29/30 | $1.57 |
  | noskill (same role, no `skills:`) | 29/30 | $1.73 |
  | old (master stub) | 24/30 | $0.67 |
  The skill was read in 2 of 30 runs, and removing it changes nothing: Haiku 4.5 already knows these
  sinks, and even the old stub catches all five vulnerable cases. The stub loses on false positives
  (decoys, argv, the hardened service). The role's gain is in what NOT to block. Conclusion: well-known
  appsec gains nothing from a skill. Skills should carry what a model cannot know: the company's own
  policies, threat model, internal APIs and stack conventions. The appsec skill stays, because listing it
  costs almost nothing, but its value is unproven.
- L7 (fix): the misses on the hardened service were all resource exhaustion (a decompression bomb, an
  unhandled exception) raised to HIGH. The role said nothing about DoS. It now treats resource exhaustion
  by a user the brief already lets in as a note, and blocks only when one cheap request from outside takes
  the service down. A re-run of 6 reps: clean-hardened 6/6 approve, and tar-slip-upload still 6/6
  changes_requested ($1.18).
