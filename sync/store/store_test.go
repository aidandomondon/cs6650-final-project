package store

import (
	"context"
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/aidandomondon/cs6650-final-project/sync/protocol"
)

// These tests use memory mode. DynamoDB mode runs the same logic plus the
// save/query calls, and is checked against the real table after deploying.

var ctx = context.Background()

func op(r string, seq int) protocol.Op {
	return protocol.Op{ReplicaID: r, Seq: seq, Lamport: seq + 1, Pixels: [][2]int{{seq, seq}}}
}

func ops(r string, from, to int) []protocol.Op {
	var out []protocol.Op
	for i := from; i < to; i++ {
		out = append(out, op(r, i))
	}
	return out
}

func keys(ops []protocol.Op) []string {
	out := []string{}
	for _, o := range ops {
		out = append(out, o.Key())
	}
	sort.Strings(out)
	return out
}

func TestAppendAndSince(t *testing.T) {
	l := NewMemory()
	fresh, _ := l.Append(ctx, append(ops("A", 0, 3), op("B", 0)))
	if len(fresh) != 4 {
		t.Fatalf("fresh = %v, want 4 ops", keys(fresh))
	}
	if vv := l.VersionVector(); !reflect.DeepEqual(vv, protocol.VersionVector{"A": 3, "B": 1}) {
		t.Errorf("vv = %v", vv)
	}

	// A client holding only A:0 is missing A:1, A:2 and B:0.
	got, _ := l.Since(ctx, protocol.VersionVector{"A": 1})
	if want := []string{"A:1", "A:2", "B:0"}; !reflect.DeepEqual(keys(got), want) {
		t.Errorf("since = %v, want %v", keys(got), want)
	}
	// An up-to-date client is missing nothing.
	if got, _ := l.Since(ctx, l.VersionVector()); len(got) != 0 {
		t.Errorf("since(current vv) = %v, want nothing", keys(got))
	}
}

func TestDuplicatesIgnored(t *testing.T) {
	l := NewMemory()
	l.Append(ctx, ops("A", 0, 1))
	fresh, _ := l.Append(ctx, []protocol.Op{op("A", 0), op("A", 1), op("A", 1)})
	if want := []string{"A:1"}; !reflect.DeepEqual(keys(fresh), want) {
		t.Errorf("fresh = %v, want %v", keys(fresh), want)
	}
	if vv := l.VersionVector(); vv["A"] != 2 {
		t.Errorf("vv[A] = %d, want 2", vv["A"])
	}
}

func TestOutOfOrderIgnored(t *testing.T) {
	l := NewMemory()
	// A:1 is lost, so A:2 arrives too early and is ignored.
	fresh, _ := l.Append(ctx, []protocol.Op{op("A", 0), op("A", 2)})
	if want := []string{"A:0"}; !reflect.DeepEqual(keys(fresh), want) {
		t.Errorf("fresh = %v, want %v", keys(fresh), want)
	}
	// The ack says vv[A] = 1, so the replica resends from A:1.
	if vv := l.VersionVector(); vv["A"] != 1 {
		t.Errorf("vv[A] = %d, want 1", vv["A"])
	}
	l.Append(ctx, ops("A", 1, 3))
	if vv := l.VersionVector(); vv["A"] != 3 {
		t.Errorf("vv[A] after resend = %d, want 3", vv["A"])
	}
}

func TestLargeBatch(t *testing.T) {
	l := NewMemory()
	l.Append(ctx, ops("A", 0, 1000))
	if got, _ := l.Since(ctx, protocol.VersionVector{"A": 10}); len(got) != 990 {
		t.Errorf("since = %d ops, want 990", len(got))
	}
}

func TestConcurrentAppends(t *testing.T) {
	l := NewMemory()
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for g := 0; g < 8; g++ { // 8 goroutines send the same 100 ops
		wg.Add(1)
		go func() {
			defer wg.Done()
			fresh, _ := l.Append(ctx, ops("A", 0, 100))
			mu.Lock()
			total += len(fresh)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if total != 100 {
		t.Errorf("ops reported new %d times, want exactly 100", total)
	}
	if got, _ := l.Since(ctx, nil); len(got) != 100 {
		t.Errorf("stored %d ops, want 100", len(got))
	}
}
