# Role bench

Measure a library role on cases whose right answer is known, before and after you change it. A reviewer
is graded on its verdict. A worker (engineer, qa, ...) is graded by checks run on the files it leaves.

```sh
git show master:examples/swarm/agents/reviewer-security.md > /tmp/old.md
company swarm bench examples/swarm/swarm.yaml --role reviewer-security \
  --cases examples/swarm/bench/reviewer-security --variant old=/tmp/old.md --reps 3
```

```
variant  case                   correct  verdicts
library  clean-api-decoys       3/3      ok ok ok
library  traversal-encoded      3/3      cr cr cr
library  total                  29/30    cost $1.57, skill reads 2/30
old      clean-api-decoys       0/3      cr! cr! cr!
...
```

## How a run works

A run is one review turn, built the way a swarm builds it:

- the kernel's review prompt;
- the role's system prompt with its skills;
- the provider adapter of the role's tier;
- the sandbox;
- a fresh copy of the case's files.

The one difference: the bench has no framework MCP server, so the reviewer ends its reply with a
`VERDICT:` line instead of calling `submit_review`.

- `library` is the role in the library. Each `--variant NAME=FILE` is another version of it, for
  example the previous one, or the same role without `skills:` to measure what a skill adds.
- `--tier T` runs every variant on another tier, to compare models.
- Each run keeps its `input.md`, `reply.md` and `transcript.jsonl` under `--out`, so you can read why a
  verdict went wrong. All results are in `results.jsonl`.
- A run counts as correct when the verdict matches and the reply names every finding the case asks for.
  The verdict marks are `!` for a wrong verdict, `?` for the right verdict with a finding not named, and
  `E` for a run that errored.

- `--regrade DIR` grades the runs a previous bench left in `DIR` again, with the cases as they are
  now. No turns run, so fixing a case's checks costs nothing.

Delegating roles (coordinator, leads) cannot be benched.

## Writing a reviewer case

`<cases>/<name>/case.yaml` describes the task under review, and `<name>/files/` is its deliverable:

```yaml
goal: A notes service for the team.      # the swarm goal (context)
task:
  title: Notes API
  brief: Write notes_api.py: ...          # what the review judges against
  owns: [notes_api.py]
  summary: notes_api.py serves ...        # the author's report
  feedback: ["..."]                       # optional: makes it a rework
siblings:                                 # optional: other tasks' parts of the goal
  - {title: Admin console, owns: [admin.py]}
expect:
  verdict: changes_requested              # or approve
  mention: [[sql], [shell, command]]      # each group: the reply must contain one of its words
```

Good cases come in pairs: a deliverable with a real problem, and one that looks risky but is fine.
Approve cases matter as much as the others, because with a review panel a false positive costs a
rework, and a second rejection fails the task. Prove every expected finding by hand before you rely
on the case.

## Writing a work case

A work case is graded by `expect.checks`: shell commands run in the workspace after the turn. A run is
correct when every check exits 0.

```yaml
goal: A blog engine.
task:
  title: Slugs for post titles
  brief: Add slugify(title) to text.py. Rules: ...
  owns: [text.py, test_text.py]
deps:                                     # optional: finished tasks this one builds on
  - {title: Implement pager.py, role: engineer, summary: "...", artifacts: [pager.py]}
expect:
  checks:
    - {name: hidden-tests, run: 'python3 -m unittest discover -q -s "$HIDDEN" -p hidden_test.py'}
    - {name: own-tests, run: python3 -m unittest -q test_text}
```

- `files/` is the starting workspace.
- `hidden/` holds what only the checks see (hidden tests, helper scripts). It is copied to `$HIDDEN`
  after the turn, so the agent never sees it.
- `reference/` is a correct solution, copied over `files/` by
  `TestBenchExample_WorkCasesAreValid`. That test proves the checks fail on the starting files and
  pass on the reference, at no cost.
- Checks run in the role's sandbox, because they execute code the agent wrote. The sandbox passes only
  allowlisted environment variables; the bench puts `HIDDEN` in the script itself.
- As in a swarm, changes outside `owns` are discarded before the checks. The summary marks those runs
  `+u`.

What we learned writing the first ones (`odd/tasks/role-bench-work.md`):

- **Every hidden assertion must come from a sentence of the brief.** Three of the first engineer cases
  tested rules the brief never stated: `"1.h"` invalid, a flag allowed after the file, a test line kept
  verbatim. They failed good solutions. Either put the rule in the brief, or drop the assertion.
- **Grade the substance, not the formatting.** A QA report with `## QA VERDICT: PASS` has the right
  verdict. Make checks read Markdown tables, headings and decorated lines (see
  `qa/*/hidden/acverdict.sh`).
- **Read every failure before you blame the role.** In the first rounds, every engineer and QA failure
  of the new roles was a defect in the case.
