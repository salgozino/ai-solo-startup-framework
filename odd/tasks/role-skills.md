# Skills for swarm roles

A role file mixes two things: how the role works in the swarm (process) and what it knows (domain).
Domain knowledge changes with the goal and is shared across roles: secure-coding guidance belongs to both
`engineer` and `reviewer-security`. This lets a role declare skills, Agent Skills directories
(`<name>/SKILL.md`), that live once next to the library. Branch: `feat/role-skills`.

## Specs

- S1 — A role declares skills by name in its frontmatter: `skills: [secure-coding-web, go-testing]`.
  A name matches `^[a-z0-9][a-z0-9-]*$`, and a name listed twice is rejected.
- S2 — swarm.yaml gets an optional `skills: <dir>`, resolved against swarm.yaml like `library`, and it
  must be a directory. If a role declares a skill and swarm.yaml has no `skills:`, the swarm does not
  start, and the error names the role.
- S3 — Every declared skill must be `<skills>/<name>/SKILL.md`, with frontmatter whose `name` equals the
  directory name and a non-empty `description` (Agent Skills spec). Other frontmatter keys such as
  `license` and `metadata` are allowed. A missing or invalid skill stops the swarm at start, with an
  error naming the role and the skill.
- S4 — Delivery is by reference, never inlined (option C, user decision 2026-12-08). The role's system
  prompt file (`<run>/prompts/<role>.md`) gets a `## Skills` section listing, per skill, its name, its
  description and the absolute path of its SKILL.md. The agent decides when to read one. Files a skill
  mentions are relative to its directory. A role without skills gets a byte-identical prompt file.
- S5 — Provider-agnostic. pi keeps `--no-skills`, so ambient skills never load and only the declared
  ones are reachable. The claude adapter passes `--add-dir` with each skill directory: without it, Read
  outside the working directory relies on the bare `Read` allow rule, which the docs warn may change.
  opencode's default policy allows `external_directory` reads, so it needs nothing.
- S6 — Sandbox: each declared skill directory is mounted read-only for that role's turns, and only that
  role's.

## Tasks

- T1 [S1, S3, S4] core/swarm: `skills:` in the role frontmatter, skill resolution and the prompt section —
  inline — commit "feat(swarm): let a role declare skills by reference" (done)
- T2 [S2, S5, S6] config `skills:`, wiring, claude `--add-dir`, sandbox mount — inline — commit
  "feat(swarm): wire role skills through config, sandbox and claude" (done)
- T3 Docs (README Swarms, examples/swarm comment) — inline — in T2's commit (done)
- T4 Validation: a real run in which an agent reads a declared skill (pi, and claude if available) — evidence L3 (done; opencode unverified, not installed)

## Log

- L1 (user, 2026-12-08): "Vamos con la opcion C, asi no gastamos tokens de mas. Si vemos qeu eso falla a
  futuro, analizamos opcion A. Me importa mas que sea compatible con todos los proveedores las skills a
  que lo fuerze el framework. En generalos los agentes ya son bastante inteligentes para saber cuando
  cargar una skill o no"
- L2 (research): claude docs (code.claude.com/docs/en/permissions): reads need no approval "within the
  working directory and additional directories". opencode docs (opencode.ai/docs/permissions): "The
  default policy allows `external_directory`". pi has no permission layer, so only bwrap limits it.
- L3 (evidence, real runs, 2026-12-08, sandbox on): a minimal swarm (coordinator + `writer` with
  `skills: [house-style]`). The skill's description says "Read it before writing any file" and its body
  requires a canary last line, so the canary appears only if the agent read SKILL.md. Goal: "Create
  hello.txt with a two-line greeting". Counted from the `read` tool calls in `turns/t1-*.jsonl`:
  - pi + anthropic/claude-haiku-4-5: read the skill in 2 of 4 runs. The other 2 wrote the file directly.
  - pi + anthropic/claude-haiku-5-5: read it in 3 of 3 runs. In 1 of them the canary is missing because
    the coordinator's brief said "exactly two lines" and the writer gave the brief precedence over the
    skill.
  - claude-code + claude-haiku-4-5: read it in 3 of 3 runs, through the sandbox and `--add-dir`.
  - opencode: unverified (CLI not installed; the sandbox does not support it either).
  About $0.03 per run. Takeaway: delivery by reference works on every provider tested. Whether the agent
  reads the skill depends on the model, and the weakest tier skips it half the time. That is the risk
  option C accepts. If it matters, revisit option A or use a stronger tier for roles with skills.
