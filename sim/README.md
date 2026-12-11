# Convergence simulator

Runs 5 replicas on one machine and sends their strokes through a messy fake network:
messages are shuffled, some are duplicated (avg 8 per trial), and 20% of deliveries are dropped and resent later.
At the end it checks three things:

1. **Converged:** every replica has the same state hash (`replica.Hash`).
2. **None lost:** every replica holds all 50 strokes.
3. **Same pixels:** every board renders exactly the pixels of its strokes (`crdt.Board.Render`), and all boards match.

By default it tests the real client stack: `replica.Replica` (stroke IDs, dedupe,
version vector, op log) on top of `crdt.Board`.

## Run

```sh
go test ./...                     # unit tests, including planted-bug checks
go run ./cmd/sim -trials 1000     # quick run
go run ./cmd/sim -board ref       # stand-in board instead of the real stack
go run ./cmd/sim -trials 1 -seed 42 -v   # replay one trial
```

The replica fsyncs every op to its log, which is slow on macOS (~0.3 s per trial).
For the full 10,000 trials, run in Linux with the temp dir in memory (about 4 s):

```sh
docker run --rm -v "$PWD/..":/src --tmpfs /tmp:rw,exec,size=2g -w /src/sim golang:1.27.1 \
  go run ./cmd/sim -trials 10000 -out /src/results/sim_results.csv
```

## Result

10,000 / 10,000 trials passed (`../results/sim_results.csv`, one row per seed).

The simulator also catches planted bugs (see `TestCatchesBrokenBoards`): a board that
counts duplicates, a board that draws in arrival order, and a CRDT that renders no strokes.

## Property tests (`property_test.go`)

Random stroke sets from 2–4 authors (with Lamport ties), 200 cases per property, on the real stack:

| Test | Property |
|---|---|
| `TestMergeCommutative` | arrival order doesn't change the board |
| `TestMergeAssociative` | (A+B)+C = A+(B+C) |
| `TestMergeIdempotent` | re-applying strokes adds nothing and changes nothing |
| `TestCatchupFillsAnySubset` | a replica holding any subset catches up fully via `Missing(vv)` |
| `TestVersionVectorIsContiguous` | vv only counts strokes with no gap before them |

Every test also checks the board renders exactly its strokes' pixels. Planted bugs each fail
at least one test: no dedupe in `Apply`, version vector ignoring gaps, `Missing` off by one,
and CRDT `Merge` dropping strokes. (Removing the dedupe inside `insert` is not caught because
`Apply` already dedupes before calling it; that check only guards log replay.)
