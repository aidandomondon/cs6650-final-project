// Package sim is the convergence simulator. It runs several fake replicas on
// one machine, delivers their strokes through a messy fake network (shuffled,
// duplicated, dropped and resent), and checks that every board ends up the same.
package sim

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
)

// Op is one stroke. It has the same fields as protocol.Op on the sync-relay branch.
type Op struct {
	ReplicaID string   `json:"r"` // replica that drew the stroke
	Seq       int      `json:"s"` // per-replica sequence number, starts at 0
	Lamport   int      `json:"l"` // Lamport timestamp, used for draw order
	Pixels    [][2]int `json:"p"` // pixels the stroke fills
}

// Board is what the simulator needs from a CRDT.
// Aidan's CRDT only has to provide these four methods to be tested here.
type Board interface {
	LocalStroke(pixels [][2]int) Op // draw a new stroke on this replica
	Apply(op Op)                    // merge a stroke from another replica; must be safe to repeat
	Hash() string                   // fingerprint of the board, in draw order
	Len() int                       // number of strokes on the board
}

// NewBoardFunc makes an empty board for one replica.
type NewBoardFunc func(replicaID string) Board

// RefBoard is a small stand-in CRDT (a grow-only set of strokes) so the
// simulator can be tested before the real CRDT is merged.
type RefBoard struct {
	id      string
	clock   int           // Lamport clock
	nextSeq int           // next sequence number for our own strokes
	strokes map[string]Op // key is "replicaID:seq", so duplicates are ignored
}

// NewRefBoard makes an empty stand-in board.
func NewRefBoard(replicaID string) Board {
	return &RefBoard{id: replicaID, strokes: map[string]Op{}}
}

// LocalStroke draws a stroke: bump the clock, give it the next seq, store it.
func (b *RefBoard) LocalStroke(pixels [][2]int) Op {
	b.clock++
	op := Op{ReplicaID: b.id, Seq: b.nextSeq, Lamport: b.clock, Pixels: pixels}
	b.nextSeq++
	b.strokes[key(op)] = op
	return op
}

// Apply merges a stroke. Lamport rule: our clock jumps past any clock we see.
func (b *RefBoard) Apply(op Op) {
	if op.Lamport > b.clock {
		b.clock = op.Lamport
	}
	b.strokes[key(op)] = op
}

// Hash sorts strokes by (Lamport, replica ID) and hashes them in that order.
func (b *RefBoard) Hash() string {
	return HashOps(mapValues(b.strokes))
}

// Len returns the number of strokes.
func (b *RefBoard) Len() int { return len(b.strokes) }

// HashOps hashes strokes in draw order. A real CRDT can reuse it for its Hash.
func HashOps(ops []Op) string {
	sorted := append([]Op(nil), ops...)
	sort.Slice(sorted, func(i, j int) bool { return drawsBefore(sorted[i], sorted[j]) })
	h := sha256.New()
	for _, op := range sorted {
		b, _ := json.Marshal(op)
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// drawsBefore is the draw order: lower Lamport first, ties go to the lower replica ID.
func drawsBefore(a, b Op) bool {
	if a.Lamport != b.Lamport {
		return a.Lamport < b.Lamport
	}
	if a.ReplicaID != b.ReplicaID {
		return a.ReplicaID < b.ReplicaID
	}
	return a.Seq < b.Seq
}

// key is a stroke's unique ID.
func key(op Op) string { return fmt.Sprintf("%s:%d", op.ReplicaID, op.Seq) }

func mapValues(m map[string]Op) []Op {
	out := make([]Op, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}
