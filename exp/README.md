# Experiments

Tools for the report's experiments. Results go in `../results/` as CSV; `python3 ../results/charts.py`
turns them into PNGs. The relay client (`wire/`) is adapted from the relay's `cmd/smoketest`,
so these measure the same way, just swept over more settings.

| Tool | Report experiment | Target |
|---|---|---|
| `cmd/catchup` | catch-up after reconnect, backlog 100–5,000 ops | 1,000 ops < 1 s |
| `cmd/fanout` | delivery latency vs number of clients on one relay | 100 clients, p99 < 200 ms |
| `cmd/partition` | Toxiproxy partition, then heal | all converge, zero lost |

The convergence simulator and property tests are in `../sim`.

## Catch-up and fan-out (against a deployed relay)

Deploy the relay with the Terraform in `infra/` on the `sync-relay` branch, then:

```sh
U=ws://<alb-dns>
go run ./cmd/catchup -url $U -reps 5 -out ../results/catchup.csv
go run ./cmd/fanout  -url $U -mode one -clients 10,50,100,200,500 -reps 3 -out ../results/fanout_one.csv
go run ./cmd/fanout  -url $U -mode all -clients 10,25,50,100,200 -dur 20s -reps 3 -out ../results/fanout_all.csv
```

- `catchup` reports two times: `network_ms` (relay sends what the reader missed) and `apply_ms`
  (a real `replica.Replica` applying those ops, with its fsynced log on local disk).
- `fanout -mode one`: one client draws 50 strokes at 50/s, all others receive.
  `-mode all`: every client draws 1 stroke/s and receives everyone else's.
- All clients run on one machine, so one clock times send and receive. Latency includes
  the internet round trip from that machine to the relay.

## Partition (local, in Docker)

Runs a fresh in-memory relay per run, Toxiproxy in front of it, and 4 real `replica.Client`s
(2 per side). Side B is cut off, both sides draw, then the cut heals.

```sh
docker network create wbnet
docker run -d --name toxiproxy --network wbnet ghcr.io/shopify/toxiproxy:2.12.0
docker run --rm --name exp --network wbnet -v "$PWD/..":/src -v <sync-relay checkout>:/relay:ro \
  --tmpfs /tmp:rw,exec,size=2g golang:1.27.1 sh -c \
  'cd /relay/sync && go build -o /tmp/relay ./cmd/relay && cd /src/exp && \
   go run ./cmd/partition -backlogs 10,100,500,1000,5000 -durations 10s -reps 3 -out /src/results/partition.csv'
```

Replica logs are on tmpfs so the numbers show sync behaviour, not macOS fsync cost.
