# Sync Protocol Specification (v1)

Replicas sync strokes through one **relay** that stores and forwards ops.
The relay never merges. each replica's CRDT merges locally.

## 1. Transport

- WebSocket at `ws://<relay-host>/ws`
  (deployed: `ws://whiteboard-<alb>.us-east-1.elb.amazonaws.com/ws`).
- One JSON message per text frame.
- Max message from a client: 8 MiB. Clients should set a read limit of at least 16 MiB.
- No authentication.

## 2. Data types

**Op** (one stroke):

```json
{"r": "A", "s": 3, "l": 9, "p": [[1, 2], [1, 3]]}
```

| Field | Meaning |
|---|---|
| `r` | Replica ID (non-empty string) |
| `s` | Per-replica sequence number: 0, 1, 2, … with no gaps |
| `l` | Lamport timestamp (used by the CRDT, ignored by the relay) |
| `p` | Pixels `[x, y]` (ignored by the relay) |

`(r, s)` is the op's unique ID. Ops are immutable.

**Version vector**: `{"A": 3, "B": 5}`. `vv[r] = n` means ops `r:0` … `r:(n-1)` are held. A missing key means 0.

## 3. Messages

| Type | Direction | Example |
|---|---|---|
| `hello` | replica → relay | `{"type":"hello","replicaId":"A","vv":{"A":3,"B":5}}` |
| `catchup` | relay → replica | `{"type":"catchup","ops":[...],"done":true}` |
| `ops` | both ways | `{"type":"ops","ops":[...]}` |
| `ack` | relay → replica | `{"type":"ack","vv":{"A":4}}` |

- **`hello`**: must be the first message on every connection. `vv` may be omitted (empty).
- **`catchup`**: every stored op with seq ≥ `vv[r]`, for each replica `r`. Sent in chunks of up to 500 ops; the last chunk has `done: true`. If nothing is missing, it is one message with `done: true` and no `ops`.
- **`ops`**: from a replica, its new ops; from the relay, newly stored ops from other replicas.
- **`ack`**: `vv[r] = n` means the relay has durably stored `r:0` … `r:(n-1)`.

## 4. Connection flow

```
Replica                                   Relay
  │── hello {A, vv} ─────────────────────►│  within 10 s
  │◄── catchup ... catchup {done:true} ───│  what vv lacks
  │◄── ack {A: n} ────────────────────────│  relay holds n of A's ops
  │── ops [A:n ...] ─────────────────────►│  resend from n
  │◄── ack {A: m} ────────────────────────│
  │◄── ops [B:...] ───────────────────────│  live ops from others
```

Live `ops` may arrive **before or between** catch-up chunks and may duplicate them.

## 5. Relay rules

- **Store**: an op is stored only if `s` equals the next expected seq for `r`. Duplicates (`s` lower) and ops arriving ahead of a missing one (`s` higher) are ignored.
- **Ack**: sent after every `ops` message, including all-duplicate ones. It is sent only after the DynamoDB write succeeds; if the write fails, there is no ack.
- **Forward**: only newly stored ops, to every other connected replica, never back to the sender.
- **Durability**: ops are kept in DynamoDB (`replicaId` + `seq`). After a restart the relay rebuilds its state from the table, so no acked op is lost.

## 6. Replica rules

A replica must:

1. Send `hello` first, with a stable `replicaId` and its full version vector.
2. Number its own ops 0, 1, 2, … with no gaps, never reusing a seq.
3. Send its own ops in ascending seq order.
4. **Accept received ops in any order and deduplicate by `(r, s)`.** Do not drop an op whose seq is ahead of the version vector.
5. Keep every own op until it is acked, and resend all ops with seq ≥ the acked count.
6. Reconnect after any disconnect, with backoff (0.5 s, 1 s, 2 s, … up to 30 s).

## 7. Disconnects

The relay closes the connection when:

- the first message is not a valid `hello` (close code 1008), or none arrives within 10 s;
- a message is malformed or larger than 8 MiB;
- 1,024 messages are queued for the replica, or a write takes longer than 5 s (slow client);
- the relay restarts, or the connection is idle for more than 1 hour (load balancer).

A valid but unexpected message (e.g. a second `hello`) is ignored. In every case the replica reconnects and catches up; no acked op is lost.

## 8. HTTP endpoints

- `GET /healthz` returns `ok`.
- `GET /stats` returns `{"connected": N, "replicas": [...], "vv": {...}}`.

## 9. Limitations

- Single relay only.
- No authentication.
- Replica IDs are trusted: two devices sharing one ID break convergence.
- No divergence detection in v1.
