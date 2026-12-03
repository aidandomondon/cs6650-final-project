package store

import (
	"context"
	"sync"

	"github.com/aidandomondon/cs6650-final-project/sync/protocol"
)

// Memory is an in-memory Store. Fast and dependency-free, for unit tests and
// local development. Everything is lost when the process exits.
type Memory struct {
	t   *tracker
	mu  sync.RWMutex
	ops map[string]map[int]protocol.Op // replica -> seq -> op
}

func NewMemory() *Memory {
	return &Memory{t: newTracker(), ops: map[string]map[int]protocol.Op{}}
}

func (m *Memory) Append(_ context.Context, ops []protocol.Op) ([]protocol.Op, error) {
	var stored []protocol.Op
	for _, op := range m.t.filterNew(ops) {
		m.mu.Lock()
		if m.ops[op.ReplicaID] == nil {
			m.ops[op.ReplicaID] = map[int]protocol.Op{}
		}
		m.ops[op.ReplicaID][op.Seq] = op
		m.mu.Unlock()
		if m.t.mark(op.ReplicaID, op.Seq) {
			stored = append(stored, op)
		}
	}
	return stored, nil
}

func (m *Memory) Since(_ context.Context, vv protocol.VersionVector) ([]protocol.Op, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []protocol.Op
	for r, from := range m.t.lacking(vv) {
		for seq, op := range m.ops[r] {
			if seq >= from {
				out = append(out, op)
			}
		}
	}
	sortOps(out)
	return out, nil
}

func (m *Memory) VersionVector() protocol.VersionVector { return m.t.versionVector() }
