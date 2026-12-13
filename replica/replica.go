package replica

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/aidandomondon/cs6650-final-project/crdt"
)

// Board size passed to the CRDT core. Rendering is an unclipped union of
// strokes, so this is informational; the UI draws a 120x80 grid.
const boardW, boardH = 120, 80

// ErrCollision means two different ops claimed the same (ReplicaID, Seq).
// With a grow-only set keyed by that ID, silently keeping one of them would
// make replicas diverge forever, so we refuse and report it.
var ErrCollision = errors.New("op id collision: same (replica, seq) with different content")

// Replica holds the full local state: every op it knows about, backed by a
// durable log. The drawing state itself (strokes, Lamport clock, rendering)
// lives in the CRDT core, crdt.Board; Replica adds what the core lacks: stroke
// IDs, dedupe, the version vector, the durable log and the offline queue. Edits go to the log first, then to memory, so drawing works
// with no network at all. It is not safe for concurrent use; wrap it in a
// mutex (or own it from one goroutine) when the sync client is added.
type Replica struct {
	id      string
	log     *log
	ops     map[string]Op  // all known ops by Key()
	vv      map[string]int // contiguous ops held per replica (next expected seq)
	board   *crdt.Board // CRDT core: strokes, Lamport clock (board.Seq), rendering
	nextSeq int // next sequence number for our own ops
	acked   int // relay holds our ops with seq < acked
}

// Open loads (or creates) the replica's state from the log at path. The
// sequence counter and Lamport clock are rebuilt from the log, so a restart
// can never reuse an ID.
func Open(id, path string) (*Replica, error) {
	if id == "" {
		return nil, errors.New("replica id must not be empty")
	}
	l, recs, err := openLog(path)
	if err != nil {
		return nil, err
	}
	r := &Replica{id: id, log: l, ops: map[string]Op{}, vv: map[string]int{}, board: crdt.NewBoard(boardW, boardH)}
	r.board.AdvanceSeq(1) // Lamport timestamps start at 1 (the core's clock starts at 0)
	for _, rec := range recs {
		switch rec.T {
		case "op":
			if rec.Op == nil {
				l.close()
				return nil, errors.New("log record of type op has no op")
			}
			r.insert(*rec.Op)
		case "ack":
			if rec.N > r.acked {
				r.acked = rec.N
			}
		}
	}
	// Never hand out a seq the relay has already stored for us.
	if r.acked > r.nextSeq {
		r.nextSeq = r.acked
	}
	return r, nil
}

// Close closes the log file.
func (r *Replica) Close() error { return r.log.close() }

// ID returns the replica ID.
func (r *Replica) ID() string { return r.id }

// Draw records a new local stroke. The op is written to the log (and fsynced)
// before the counter advances or the op becomes visible.
func (r *Replica) Draw(pixels [][2]int) (Op, error) {
	op := Op{ReplicaID: r.id, Seq: r.nextSeq, Lamport: r.board.Seq, Pixels: append([][2]int(nil), pixels...)}
	if err := r.log.append(record{T: "op", Op: &op}); err != nil {
		return Op{}, err
	}
	r.insert(op)
	return op, nil
}

// Apply merges remote ops (from a catch-up, a live batch, or a peer file).
// It is idempotent: ops already held are skipped. It returns how many were new.
// Receiving one of our own ops that we do not hold (lost log, recovered from
// the relay) advances our counter past it, so IDs are never reused.
func (r *Replica) Apply(ops []Op) (int, error) {
	n := 0
	for _, op := range ops {
		if op.ReplicaID == "" || op.Seq < 0 {
			return n, fmt.Errorf("invalid op %q", op.Key())
		}
		if have, ok := r.ops[op.Key()]; ok {
			if !have.equal(op) {
				return n, fmt.Errorf("%w: %s", ErrCollision, op.Key())
			}
			continue
		}
		if err := r.log.append(record{T: "op", Op: &op}); err != nil {
			return n, err
		}
		r.insert(op)
		n++
	}
	return n, nil
}

// insert updates in-memory state only. Callers log first.
func (r *Replica) insert(op Op) {
	if _, ok := r.ops[op.Key()]; ok {
		return
	}
	r.ops[op.Key()] = op
	for {
		if _, ok := r.ops[fmt.Sprintf("%s:%d", op.ReplicaID, r.vv[op.ReplicaID])]; !ok {
			break
		}
		r.vv[op.ReplicaID]++
	}
	coords := make([]crdt.CoordinatePair, len(op.Pixels))
	for i, p := range op.Pixels {
		coords[i] = crdt.CoordinatePair{X: p[0], Y: p[1]}
	}
	r.board.Merge(&crdt.Stroke{Pixels: crdt.NewSet(coords), LamportTimestamp: op.Lamport})
	// Lamport rule: our clock moves past every timestamp we have seen.
	if op.Lamport >= r.board.Seq {
		r.board.AdvanceSeq(op.Lamport + 1)
	}
	if op.ReplicaID == r.id && op.Seq >= r.nextSeq {
		r.nextSeq = op.Seq + 1
	}
}

// Pending returns our own ops the relay has not acknowledged yet, in order.
// This is the offline queue: send these in an `ops` batch on reconnect.
func (r *Replica) Pending() []Op {
	var out []Op
	for seq := r.acked; seq < r.nextSeq; seq++ {
		if op, ok := r.ops[fmt.Sprintf("%s:%d", r.id, seq)]; ok {
			out = append(out, op)
		}
	}
	return out
}

// Ack records the relay's version vector from an `ack` message. Only our own
// entry matters here: the relay now holds our ops with seq below vv[id].
func (r *Replica) Ack(vv map[string]int) error {
	n := vv[r.id]
	if n <= r.acked {
		return nil
	}
	if err := r.log.append(record{T: "ack", N: n}); err != nil {
		return err
	}
	r.acked = n
	return nil
}

// VersionVector returns a copy of the contiguous-ops-held vector, for `hello`.
func (r *Replica) VersionVector() map[string]int {
	out := make(map[string]int, len(r.vv))
	for k, v := range r.vv {
		out[k] = v
	}
	return out
}

// Missing returns the ops a peer with version vector vv does not hold.
func (r *Replica) Missing(vv map[string]int) []Op {
	var out []Op
	for _, op := range r.Ops() {
		if op.Seq >= vv[op.ReplicaID] {
			out = append(out, op)
		}
	}
	return out
}

// Ops returns every known op in draw order: (Lamport, ReplicaID, Seq).
func (r *Replica) Ops() []Op {
	out := make([]Op, 0, len(r.ops))
	for _, op := range r.ops {
		out = append(out, op)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Lamport != b.Lamport {
			return a.Lamport < b.Lamport
		}
		if a.ReplicaID != b.ReplicaID {
			return a.ReplicaID < b.ReplicaID
		}
		return a.Seq < b.Seq
	})
	return out
}

// Pixels returns the set of filled pixels on the board (union of all strokes).
func (r *Replica) Pixels() map[[2]int]struct{} {
	grid := r.board.Render()
	g := make(map[[2]int]struct{}, grid.FilledPixels.Length())
	for p := range grid.FilledPixels.All() {
		g[[2]int{p.X, p.Y}] = struct{}{}
	}
	return g
}

// Hash returns a hex SHA-256 of the board state: every op in canonical order,
// with each op's pixels sorted. Two replicas that hold the same ops always
// produce the same hash, and replicas holding different ops almost surely
// differ, so matching hashes at quiescence mean the replicas converged.
func (r *Replica) Hash() string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, op := range r.Ops() {
		px := append([][2]int(nil), op.Pixels...)
		sort.Slice(px, func(i, j int) bool {
			if px[i][0] != px[j][0] {
				return px[i][0] < px[j][0]
			}
			return px[i][1] < px[j][1]
		})
		op.Pixels = px
		_ = enc.Encode(op) // encoding plain structs into a hash cannot fail
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Status summarizes the replica for the CLI and for logs.
type Status struct {
	ID      string
	Ops     int
	Pixels  int
	Pending int
	Acked   int
	NextSeq int
	Lamport int
	VV      map[string]int
	Hash    string
}

func (r *Replica) Status() Status {
	return Status{
		ID: r.id, Ops: len(r.ops), Pixels: len(r.Pixels()), Pending: len(r.Pending()),
		Acked: r.acked, NextSeq: r.nextSeq, Lamport: r.board.Seq - 1,
		VV: r.VersionVector(), Hash: r.Hash(),
	}
}
