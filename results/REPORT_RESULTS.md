# Results

Cloud runs used the relay on AWS (one Fargate task, 0.5 vCPU / 1 GB, behind a load balancer, DynamoDB as the op store). Test clients ran on one laptop. Raw data is in `results/*.csv`; charts come from `results/charts.py`.

| Experiment | Target | Result | Met? |
|---|---|---|---|
| 1. Convergence | 100% of 10,000 trials | 10,000 / 10,000 | Yes |
| 2. Catch-up of 1,000 offline strokes | under 1 s | relay 248 ms; client apply 3.2 s | Relay yes, client no |
| 3. 100 clients on one relay | p99 under 200 ms | 0.5 vCPU: 186–255 ms. 2 vCPU: 77 ms (151 ms at 200 clients) | Borderline, then yes |
| 4. Partition and heal | all converge, zero lost | 27 / 27 converged, 0 lost, ~1.3 s to recover | Yes |

---

## Experiment 1: Convergence under a messy network

**Setup.** 5 replicas running the real client code, connected by a fake network that shuffles messages, sometimes delivers them twice, and drops about 20% of deliveries and resends them later. Each trial draws 50 strokes. A trial passes if every replica ends with the same hash, all 50 strokes, and the same pixels. We ran 10,000 trials with different random seeds.

| Per trial | |
|---|---|
| Messages delivered | 200–220 (avg 208) |
| Duplicates | 0–20 (avg 8) |
| Dropped and resent | 25–87 (avg 52) |
| **Trials that converged with no lost strokes** | **10,000 / 10,000** |

We also have property tests (200 random cases each) for the CRDT rules: commutative, associative and idempotent merges, catch-up from any subset of strokes, and version vectors. All pass.

![All simulator and property tests passing](sim_tests_screenshot.png)

![10,000 / 10,000 trials converged](sim_10k_screenshot.png)

**What this means.** Every trial ended with identical boards. To check that the tests can actually catch mistakes, we planted three broken boards (counting duplicates, drawing in arrival order, drawing nothing), and all three were caught. One small gap: strokes with the same timestamp aren't tie-broken by replica ID. That's harmless now, but it would matter if colors or an eraser were added.

---

## Experiment 2: Catch-up after reconnect

**Setup.** While one client is offline, another draws N strokes through the AWS relay. We time how long the relay takes to send the missed strokes, and how long the client takes to apply them. 5 runs per N.

![Catch-up after reconnect](catchup.png)

| Strokes missed | Size | Relay catch-up (median) | Client apply (median) |
|---|---|---|---|
| 100 | 5 KB | 153 ms | 0.29 s |
| 500 | 25 KB | 167 ms | 1.57 s |
| 1,000 | 52 KB | 248 ms | 3.16 s |
| 2,000 | 107 KB | 390 ms | 6.53 s |
| 5,000 | 272 KB | 704 ms | 16.8 s |

**What this means.** The relay is fast because it sends only what the client is missing. The client is slow because it saves each stroke to disk separately (about 3 ms each). Saving the whole batch at once would fix it.

---

## Experiment 3: Many clients on one relay

**Setup.** A load generator opens N clients to the AWS relay. In "one draws", one client sends a burst of 50 strokes and the rest receive them. In "all draw", every client draws 1 stroke per second for 20 s. Latency is send time to receive time at each other client. Median of 3 runs.

![Delivery latency vs clients](fanout.png)

| Clients | One draws: p50 / p99 | All draw: p50 / p99 |
|---|---|---|
| 10 | 42 / 107 ms | 39 / 114 ms |
| 50 | 47 / 119 ms | 43 / 118 ms |
| 100 | 67 / 186 ms | 48 / 255 ms |
| 200 | 122 / 600 ms | 7.8 s / 19.2 s |
| 500 | 499 ms / 1.7 s | – |

**What this means.** Up to 50 clients, latency is flat (about 40 ms, mostly the internet round trip). At 100 clients we're right at the 200 ms target. At 200 clients all drawing, the relay must send about 38,000 messages per second, its CPU hits 100%, and latency jumps to seconds. No strokes were lost in any run.

### Follow-up: a bigger relay

We resized the relay from 0.5 vCPU to 2 vCPU with Terraform (no code change) and reran "all draw". The 0.5 vCPU numbers below are from this rerun, so they differ a little from the table above.

![Bigger relay: 0.5 vCPU vs 2 vCPU](relay_size.png)

| Clients | p99 at 0.5 vCPU | p99 at 2 vCPU | Relay CPU (0.5 / 2 vCPU) |
|---|---|---|---|
| 100 | 210 ms | 77 ms | |
| 150 | 7.7 s | 108 ms | 100% / under 30% |
| 200 | 21.3 s | 151 ms | 100% / under 30% |
| 300 | – | 500 ms | – / about 50% |

**What this means.** With 4× the CPU, 200 clients went from 21 s to 151 ms, under target. That matches the small relay's CPU being maxed out (the bigger task also has more memory and network capacity). At 300 clients the relay was only half busy, so the limit was likely our one laptop receiving about 85,000 messages per second. In one 300-client run, 5,980 deliveries (0.3%) were missing on the test side, but the relay had stored every stroke.

---

## Experiment 4: Partition and recovery

**Setup.** 4 clients, 2 per side, connect to a local relay through Toxiproxy. We cut one side off, both sides keep drawing, then we heal and time how long until every client has every stroke. We varied strokes drawn during the cut and the cut length. 3 runs each, 27 total.

![Recovery after partition](partition.png)

| Strokes per side | Cut length | Converged | Lost | Recovery |
|---|---|---|---|---|
| 10 | 10 s | 3 / 3 | 0 | 1.25 s |
| 100 | 10 s | 3 / 3 | 0 | 1.24 s |
| 1,000 | 10 s | 3 / 3 | 0 | 1.26 s |
| 5,000 | 10 s | 3 / 3 | 0 | 1.30 s |
| 100 | 2 s | 3 / 3 | 0 | 1.03 s |
| 100 | 60 s | 3 / 3 | 0 | 1.38 s |

(Full table, including 500 strokes and 5 s / 30 s cuts, is in `partition.csv`.)

**What this means.** Every run converged with zero lost strokes, and both sides kept working during the cut (availability over consistency, as planned). Recovery time is mostly the client waiting for its next reconnect attempt, not syncing. It retries with growing gaps up to 5 s, so in a real outage recovery could take anywhere from 0 to 5 s.

---

## Summary

- **Correctness held:** 10,000 / 10,000 trials, all property tests, and zero strokes lost in partitions.
- **Two slow spots, both outside the CRDT:** the client saving to disk once per stroke during catch-up, and the small relay running out of CPU at 150–200 active clients. A 2 vCPU relay fixed the second one (200 clients: 21 s → 151 ms).
- **Limits:** all clients ran from one laptop, each point is 3–5 runs, the partition test used a local relay, and the CRDT supports strokes only.
