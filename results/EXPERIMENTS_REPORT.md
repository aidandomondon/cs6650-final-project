# Experiments Report

**CS6650 Final Project: Offline-First Collaborative Whiteboard**

Our whiteboard lets several people draw on the same board, even while offline. Each person's replica merges strokes with a CRDT, so no server decides conflicts. A relay server stores strokes and forwards them. On reconnect, a replica sends its version vector (how many strokes it has from each person), and the relay sends back only what is missing. We ran four experiments on our real code: the CRDT, the client and the relay. Cloud runs used the relay on AWS (one Fargate task, 0.5 vCPU / 1 GB, behind a load balancer, with DynamoDB as the op store). The test clients ran on one laptop. Code: `sim/` and `exp/`. Raw data and charts: `results/`.

| Experiment | Target | Result | Met? |
|---|---|---|---|
| 1. Convergence | 100% of 10,000 trials | 10,000 / 10,000 | Yes |
| 2. Catch-up of 1,000 offline strokes | under 1 s | relay 248 ms; client apply 3.2 s | Relay yes, client no |
| 3. 100 clients on one relay | p99 under 200 ms | 0.5 vCPU: 186–255 ms; 2 vCPU: 77 ms | Borderline, then yes |
| 4. Partition and heal | all converge, zero lost | 27 / 27 converged, 0 lost | Yes |

---

## Experiment 1: Convergence under a messy network

**Purpose and tradeoff.** We chose availability over a central authority: no server puts strokes in order, and every replica merges on its own. The cost is that we have to show every replica still ends up with the same board (eventual consistency), even when messages arrive late, out of order or twice.

**Setup.** A simulator runs 5 replicas of the real client code in one process. A fake network between them shuffles messages, sometimes delivers them twice, and drops about 20% of deliveries and resends them later. Each trial draws 50 strokes. A trial passes only if all replicas end with the same hash, all 50 strokes and the same pixels. We ran 10,000 trials with different seeds. We also wrote property tests for the CRDT rules (200 random cases each, 2–4 authors, including strokes with the same timestamp).

**Results.**

| Per trial | Delivered | Duplicates | Dropped and resent | Converged, nothing lost |
|---|---|---|---|---|
| Range (avg) | 200–220 (208) | 0–20 (8) | 25–87 (52) | **10,000 / 10,000 trials** |

All property tests pass: commutative, associative, idempotent, catch-up from any subset, and version vectors.

![All simulator and property tests pass](sim_tests_screenshot.png)

![10,000 / 10,000 trials converged](sim_10k_screenshot.png)

**Analysis.** Every trial converged, so the merge does not depend on delivery order and is safe against duplicates. That is the evidence that our "no central server" choice is still correct. To make sure the tests can fail, we planted three broken boards (one counts duplicates, one draws in arrival order, one draws nothing), and the tests caught all three. One gap: strokes with the same timestamp are not tie-broken by replica ID. That is harmless now, because drawing only adds pixels, but it would matter with colors or an eraser.

**Limitations.** The network is simulated in one process, so there is no real timing and no crashes. Trials are small (5 replicas, 50 strokes). The CRDT only supports adding strokes. Random testing builds confidence but cannot prove there are no bugs.

---

## Experiment 2: Catch-up after reconnect

**Purpose and tradeoff.** An offline user should catch up quickly (target: 1,000 strokes in under 1 s). Two tradeoffs: sending only the missing strokes using version vectors, instead of the whole board; and on the client, saving every stroke to disk right away (safe if it crashes) versus speed.

**Setup.** While one client is offline, another draws N strokes through the AWS relay. We time (1) the relay sending the missed strokes after the client says hello with its version vector, and (2) the client applying them to its board and op log. N = 100 to 5,000, 5 runs each.

![Catch-up after reconnect](catchup.png)

| Strokes missed | Size | Relay catch-up (median) | Client apply (median) |
|---|---|---|---|
| 100 | 5 KB | 153 ms | 0.29 s |
| 1,000 | 52 KB | 248 ms | 3.16 s |
| 2,000 | 107 KB | 390 ms | 6.53 s |
| 5,000 | 272 KB | 704 ms | 16.8 s |

**Analysis.** The relay side meets the target easily: 50 times more strokes only took about 4.6 times longer, and 1,000 strokes are only 52 KB, because only missing strokes are sent. The client misses the target. Its time grows in a straight line, at about 3 ms per stroke, which is the cost of forcing each stroke to disk (fsync) one at a time. So durability per stroke is the bottleneck, not the network. Saving a whole batch with one disk sync would keep the same crash safety for the batch and should bring 1,000 strokes well under 1 s.

**Limitations.** The client was measured on macOS, where fsync is slow, so Linux would likely be faster. The offline client is a fresh connection that reports a version vector, not a real disconnect. There was one writer. The batch-save fix was not built or tested.

---

## Experiment 3: Many clients on one relay

**Purpose and tradeoff.** A single relay keeps the design simple, with one place that stores everything and no coordination between servers. The cost is that it must send every stroke to every other client, so the work grows roughly with clients × clients. We wanted to find how many clients one relay can serve at p99 under 200 ms, and whether scaling up (a bigger machine) helps before we would need to scale out (more relays).

**Setup.** A load generator opens N lightweight WebSocket clients to the AWS relay. They speak the relay's protocol but skip the full client, so disk saves are not included. "One draws": one client sends a burst of 50 strokes and everyone else receives them. "All draw": every client draws 1 stroke per second for 20 s. Latency is send time to receive time at each other client. All clients run in one program, so they share one clock. Median of 3 runs. We then resized the relay from 0.5 to 2 vCPU with Terraform (no code change) and reran "all draw".

![Delivery latency vs clients (0.5 vCPU)](fanout.png)

| Clients | One draws: p50 / p99 | All draw: p50 / p99 | Relay sends (all draw) |
|---|---|---|---|
| 10 | 42 / 107 ms | 39 / 114 ms | ~90 msg/s |
| 50 | 47 / 119 ms | 43 / 118 ms | ~2,300 msg/s |
| 100 | 67 / 186 ms | 48 / 255 ms | ~9,400 msg/s |
| 200 | 122 / 600 ms | 7.8 s / 19.2 s | ~38,000 msg/s |

![Bigger relay: 0.5 vCPU vs 2 vCPU](relay_size.png)

| Clients (all draw) | p99 at 0.5 vCPU | p99 at 2 vCPU | Relay CPU peak (0.5 / 2 vCPU) |
|---|---|---|---|
| 100 | 210 ms | 77 ms | – |
| 150 | 7.7 s | 108 ms | 100% / under 30% |
| 200 | 21.3 s | 151 ms | 100% / under 30% |
| 300 | – | 500 ms | – / about 50% |

**Analysis.** Up to 50 clients, latency stays flat at about 40 ms, which is mostly the internet round trip. At 100 clients we are at the target. At 200 clients all drawing, the relay must send about 38,000 messages per second, its CPU hits 100%, messages queue up, and p99 jumps to seconds. No strokes were lost: the system got slow, not wrong. With 2 vCPU, 200 clients dropped from 21 s to 151 ms with CPU under 30%, which points to CPU as the limit. At 300 clients p99 rose to 500 ms while the relay was only about half busy, so the limit likely moved to our laptop. Conclusion: one relay is fine for a class-sized board, and scaling up buys a lot of headroom. Beyond that, the next step would be scaling out, for example splitting boards across relays.

**Limitations.** All clients ran from one laptop, which shares its CPU and network. Each point is 3 runs of 20 s. The 0.5 vCPU numbers varied between runs (210 vs 255 ms at 100 clients). The bigger task also had more memory and network capacity, not just CPU. In one 300-client run, 0.3% of deliveries were missing on the test side, but the relay had stored every stroke. Scaling out was not tested.

---

## Experiment 4: Partition and recovery

**Purpose and tradeoff.** This is the CAP choice. During a network split, we chose availability (both sides keep drawing) over consistency (blocking until reconnect). The cost is that the two sides diverge and must reconcile after the split, without losing anything. A second tradeoff is the client's reconnect backoff: retrying often recovers faster, but puts more load on the relay during an outage.

**Setup.** 4 clients, 2 per side, connect to a local relay through Toxiproxy (in Docker). We cut one side off, both sides keep drawing, then we heal and time how long until every client has every stroke. We varied strokes per side (10 to 5,000) and cut length (2 to 60 s), 3 runs each, 27 runs in total.

![Recovery after partition](partition.png)

| Strokes per side | 10 | 100 | 1,000 | 5,000 | 100 | 100 |
|---|---|---|---|---|---|---|
| Cut length | 10 s | 10 s | 10 s | 10 s | 2 s | 60 s |
| Converged / lost | 3/3, 0 | 3/3, 0 | 3/3, 0 | 3/3, 0 | 3/3, 0 | 3/3, 0 |
| Recovery (median) | 1.25 s | 1.24 s | 1.26 s | 1.30 s | 1.03 s | 1.38 s |

(The 500-stroke, 5 s and 30 s runs are in `partition.csv`.)

**Analysis.** All 27 runs converged with zero lost strokes, and both sides kept working during the cut, so the AP choice worked as planned. Recovery stayed around 1.3 s whether a side drew 10 or 5,000 strokes, so syncing the backlog is cheap. Most of the time is the client waiting for its next reconnect attempt: it retries with growing gaps (0.2 s, 0.4 s, 0.8 s … capped at 5 s). Because our cuts were whole seconds, the next retry always landed about 1.2 s after the heal. In a real outage the wait could be anywhere from 0 to 5 s. Conclusion: recovery time is set by the backoff setting, not by how much was drawn.

**Limitations.** The relay ran locally, because Toxiproxy has to sit between the clients and the relay. We tested only one kind of split (one side cut off from the relay), with 4 clients. The whole-second cuts lined up with the retry timer. Relay crashes were not tested.

---

## Conclusion

- **Correctness held.** 10,000 / 10,000 trials converged, all property tests passed, and no partition lost a stroke.
- **Both slow spots are outside the CRDT.** One is the client saving each stroke to disk separately during catch-up (fix: one save per batch). The other is the small relay's CPU at 150–200 active clients (2 vCPU fixed it: 21 s → 151 ms).
- **Overall limits.** All clients ran from one laptop, each point is 3–5 runs, the partition test used a local relay, and the CRDT supports strokes only.
