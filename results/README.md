# Results

Relay: Sharvari's `sync-relay` branch (commit `1c2ab21`) deployed with its own
Terraform (1 Fargate task, 0.5 vCPU / 1 GB, ALB, DynamoDB, us-east-1). Clients: Shraavya's
`replica` package on Aidan's `crdt` core. Tools: `../sim` and `../exp`. Charts: `python3 charts.py`.

## Summary vs report targets

| Experiment | Target | Result | Met? |
|---|---|---|---|
| Convergence, 5 replicas, shuffled/duplicated/dropped messages | 100% of 10,000 trials | 10,000 / 10,000 | ✅ |
| Catch-up of 1,000 offline ops | < 1 s | relay: 248 ms median; client applying them: 3.2 s on macOS | ✅ relay / ❌ end to end on macOS |
| 100 clients, p99 delivery | < 200 ms | 186 ms (one writer), 255 ms (all writing), median of 3 runs | borderline |
| Partition, then heal | all converge, zero lost | 27 / 27 runs converged, 0 lost; recovery 1.0–1.4 s | ✅ |

## 1. Convergence simulator (`sim_results.csv`)

10,000 seeds, 5 replicas, 50 strokes, some messages duplicated (avg 8 per trial), 20% of deliveries dropped and resent. Every trial ended with
the same hash, all 50 strokes, and every board rendering exactly its strokes' pixels. Property tests
(commutative, associative, idempotent, catch-up, version vector) pass 200 random cases each, and each
planted bug fails at least one test (see `../sim/README.md`).

## 2. Catch-up (`catchup.csv`, `catchup.png`)

Median of 5 runs (min–max):

| Ops missed | Relay catch-up | Client apply (macOS) |
|---|---|---|
| 100 | 153 ms (112–309) | 291 ms |
| 500 | 167 ms (163–223) | 1.57 s |
| 1,000 | 248 ms (209–295) | 3.16 s |
| 2,000 | 390 ms (342–430) | 6.53 s |
| 5,000 | 704 ms (456–933) | 16.8 s |

The relay meets the target easily, even at 5,000 ops. The client does not: `replica.Apply` fsyncs the
log once per op, which costs ~3.2 ms per op on macOS. The same 1,000 ops apply in 2 ms with the log in
memory and 76 ms on a Linux disk, so it's the fsync, not the CRDT. One fsync per batch would fix it.

## 3. Delivery latency vs clients (`fanout_one.csv`, `fanout_all.csv`, `fanout.png`)

p99 in ms, median of 3 runs (clients and relay ~ internet round trip apart):

| Clients | One client draws (50/s) | Every client draws (1/s each) |
|---|---|---|
| 10 | 107 | 114 |
| 25 | – | 114 |
| 50 | 119 | 119 |
| 100 | 186 (164–294) | 255 (176–330) |
| 200 | 600 | 19,214 |
| 500 | 1,709 | – |

No strokes were lost in any run. Up to 50 clients, latency is flat (~40 ms p50, mostly the network).
At 100 it is right at the 200 ms target. At 200 clients all drawing, the relay has to send ~38,000
messages/s and its CPU hit 100% (CloudWatch), so it falls behind and latency grows to seconds. That
matches the report's expectation that the relay's broadcast fan-out is the bottleneck; a bigger task
or batching broadcasts would move the limit.

`fanout_one_first_try.csv` is the first attempt; its 10-client runs (p99 0.6–1.3 s) ran right after
the 5,000-op catch-up runs, and a rerun on an idle relay gave 107–118 ms, so those rows were replaced.

## 4. Partition (`partition.csv`, `partition.png`)

4 real clients, 2 per side, Toxiproxy cutting side B off from the relay (local relay, Docker, logs in
memory). 27 runs: backlog 10–5,000 strokes per side, partitions 2–60 s.

- Every run converged with zero lost strokes. Side A kept syncing with itself during the cut.
- Recovery after heal was 1.0–1.4 s and barely depends on backlog (1.25 s at 10, 1.30 s at 5,000).
- Nearly all of that is waiting for the client's next reconnect attempt: it retries after 0.2, 0.4,
  0.8, 1.6 s, ... up to every 5 s. The actual sync after reconnecting is under ~0.1 s even for 10,000
  strokes. So in practice recovery is up to ~5 s after a long outage, set by the backoff cap.

## 5. Bigger relay (`fanout_cpu512.csv`, `fanout_cpu2048.csv`, `fanout_cpu2048_300.csv`, `relay_size.png`)

Same relay deployment resized with `terraform apply -var task_cpu=2048 -var task_memory=4096`
(no code change). Mode `all`, 20 s, 3 reps, median p99:

| Clients | 0.5 vCPU | 2 vCPU |
|---|---|---|
| 50 | 152 ms | 78 ms |
| 100 | 210 ms | 77 ms |
| 150 | 7.7 s | 108 ms |
| 200 | 21.3 s | 151 ms |
| 300 | – | 500 ms |

Relay CPU (CloudWatch, peak): 100% at 150–200 clients on 0.5 vCPU; under 30% at 200 and about 50% at 300 on 2 vCPU,
so at 300 the single load-generating laptop (~85,000 deliveries/s) is the likely limit. One 300-client rep missed
5,980 deliveries (one client's share: one receiver missing everything or one sender's strokes not forwarded; we couldn't tell which); the relay's `/stats` showed all 20 strokes stored for every client and logged
no errors or dropped clients.
