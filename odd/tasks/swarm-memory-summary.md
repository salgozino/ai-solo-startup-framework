# Swarm summary into the owner's Engram (T18)

When a swarm ends, the framework saves a summary of the run into the owner's own Engram, so the next
session in that project knows what the swarm did. (P6 leftover of `swarm-migration.md`.) Branch:
`feat/swarm-memory-summary`.

## Specs (user decisions, 2026-12-08)

- S1 — On by default when the `engram` CLI is installed; `memory: {summary: off}` in swarm.yaml turns it off.
- S2 — Engram project: the repository's name. A `--repo` run uses the seeded repository's name; any other
  run, the git repository `swarm run` was started from; outside a repository, `swarm`.
- S3 — Saved whenever the swarm ends (done or failed), with the status in it. An interrupted run (Ctrl-C)
  has not ended and saves nothing; when it is resumed and ends, it saves then.
- S4 — Content: goal, outcome (status, tasks done/failed, cost, active time), the coordinator's summary,
  where the result is (result directory, delivered branch and repository), the run directory.
  `--topic swarm/<run>` so a resumed run that ends again updates the same memory.
- S5 — Written with `engram save` into the owner's default store (never the run's own `ENGRAM_DATA_DIR`),
  update check off, bounded by a timeout. A failure is reported and never fails the run. Tests never touch
  the owner's store.

## Tasks

- T1 [S1,S5] config `memory.summary` — inline (done)
- T2 [S2,S3,S4,S5] save at the end of `startSwarm`, tests with a fake engram — inline (done)
- T3 Real run, found with `engram search`, then removed — inline — evidence L2 (done)
- T4 Fix found by T3: resuming a run that had already ended delivered it again (`<branch>-2`, a T10d defect) and summarized it again — inline (done)

## Log

- L1 (user, 2026-12-08): "si por defecto si engram esta instalado / proyecto de engram es el nombre del repo /
  Si, al terminar siempre / Si avanza con eso".
- L2 (evidence, real run, pi + Haiku, $0.06): a seeded throwaway repository `t18-demo`. The run ended done,
  delivered `feat/add-farewell-function` and printed "memory: summary saved to Engram project t18-demo".
  `mem_search` in project t18-demo found it: type session_summary, topic_key swarm/t18, with the goal,
  outcome (2 tasks done, $0.06, 36s), the coordinator's summary, the seed, the delivered branch and the run
  directory. A resume of the same run saved again under the same topic: the same observation with
  revision_count 2, no duplicate. The test observation was then hard-deleted from the owner's store.
- L3 (defect found by L2): that resume of an already-ended run also delivered again (`feat/add-farewell-function-2`)
  — a T10d defect. Fixed: when the run had already ended before this start, neither delivery nor summary
  happens again, and the command says so. Regression test, and re-checked for real: no third branch, no save.
