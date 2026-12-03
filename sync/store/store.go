// Package store holds the relay's durable op log.
//
// The relay does not merge or interpret strokes. Its role is limited to
// tracking which operations it has seen and identifying operations missing
// from a given version vector.
package store

import (
	"context"
	"sort"
	"sync"

	"github.com/aidandomondon/cs6650-final-project/sync/protocol"
)

// Store is the op log.
type Store interface {
	// Append durably stores ops. It returns only the ops that were new, so
	// the relay forwards each op to other replicas at most once.
	Append(ctx context.Context, ops []protocol.Op) ([]protocol.Op, error)

	// Since returns every stored op the given version vector lacks.
	Since(ctx context.Context, vv protocol.VersionVector) ([]protocol.Op, error)

	// VersionVector returns the highest contiguous count stored per replica.
	VersionVector() protocol.VersionVector
}

// tracker records which (replica, seq) pairs are stored and maintains the
// contiguous version vector.
// If A:3 arrives before A:2, vv["A"] stays at 2 until A:2 fills the gap, then jumps to 4.
type tracker struct {
	mu      sync.Mutex
	next    map[string]int              // contiguous count per replica
	pending map[string]map[int]struct{} // stored seqs above the gap
	max     map[string]int              // highest seq+1 stored per replica (gaps included)
}

func newTracker() *tracker {
	return &tracker{
		next:    map[string]int{},
		pending: map[string]map[int]struct{}{},
		max:     map[string]int{},
	}
}

// reports whether the op is already stored.
func (t *tracker) seenLocked(r string, seq int) bool {
	if seq < t.next[r] {
		return true
	}
	_, ok := t.pending[r][seq]
	return ok
}

// returns the ops not yet stored, also dropping duplicates within the batch itself.
func (t *tracker) filterNew(ops []protocol.Op) []protocol.Op {
	t.mu.Lock()
	defer t.mu.Unlock()
	batch := map[string]struct{}{}
	var out []protocol.Op
	for _, op := range ops {
		k := op.Key()
		if _, dup := batch[k]; dup || t.seenLocked(op.ReplicaID, op.Seq) {
			continue
		}
		batch[k] = struct{}{}
		out = append(out, op)
	}
	return out
}

// records a stored op. Returns false if it was already recorded (another
// goroutine stored it concurrently).
func (t *tracker) mark(r string, seq int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seenLocked(r, seq) {
		return false
	}
	if seq+1 > t.max[r] {
		t.max[r] = seq + 1
	}
	if seq != t.next[r] {
		if t.pending[r] == nil {
			t.pending[r] = map[int]struct{}{}
		}
		t.pending[r][seq] = struct{}{}
		return true
	}
	t.next[r]++
	for {
		if _, ok := t.pending[r][t.next[r]]; !ok {
			break
		}
		delete(t.pending[r], t.next[r])
		t.next[r]++
	}
	return true
}

func (t *tracker) versionVector() protocol.VersionVector {
	t.mu.Lock()
	defer t.mu.Unlock()
	return protocol.VersionVector(t.next).Copy()
}

// returns per replica, the first seq the given vv lacks, for every
// replica that has stored ops beyond it.
func (t *tracker) lacking(vv protocol.VersionVector) map[string]int {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]int{}
	for r, m := range t.max {
		if m > vv[r] {
			out[r] = vv[r]
		}
	}
	return out
}

func sortOps(ops []protocol.Op) {
	sort.Slice(ops, func(i, j int) bool {
		if ops[i].ReplicaID != ops[j].ReplicaID {
			return ops[i].ReplicaID < ops[j].ReplicaID
		}
		return ops[i].Seq < ops[j].Seq
	})
}
