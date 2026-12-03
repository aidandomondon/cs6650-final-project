package store

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/aidandomondon/cs6650-final-project/sync/protocol"
)

// Every Store implementation must pass the same contract tests.
func implementations() map[string]func() Store {
	return map[string]func() Store{
		"memory": func() Store { return NewMemory() },
		"dynamo": func() Store { return NewDynamo(newFakeDynamo(), "ops") },
	}
}

func op(r string, seq int) protocol.Op {
	return protocol.Op{ReplicaID: r, Seq: seq, Lamport: seq + 1, Pixels: [][2]int{{seq, seq}}}
}

func keys(ops []protocol.Op) []string {
	out := []string{}
	for _, o := range ops {
		out = append(out, o.Key())
	}
	return out
}

func TestStoreContract(t *testing.T) {
	ctx := context.Background()
	for name, mk := range implementations() {
		t.Run(name, func(t *testing.T) {
			t.Run("append and since", func(t *testing.T) {
				s := mk()
				new, _ := s.Append(ctx, []protocol.Op{op("A", 0), op("A", 1), op("A", 2), op("B", 0)})
				if len(new) != 4 {
					t.Fatalf("new = %v, want 4 ops", keys(new))
				}
				if vv := s.VersionVector(); !reflect.DeepEqual(vv, protocol.VersionVector{"A": 3, "B": 1}) {
					t.Errorf("vv = %v", vv)
				}
				// A client that has A:0 only and nothing from B.
				got, _ := s.Since(ctx, protocol.VersionVector{"A": 1})
				if want := []string{"A:1", "A:2", "B:0"}; !reflect.DeepEqual(keys(got), want) {
					t.Errorf("since = %v, want %v", keys(got), want)
				}
				if got[0].Lamport != 2 || !reflect.DeepEqual(got[0].Pixels, [][2]int{{1, 1}}) {
					t.Errorf("op payload not preserved: %+v", got[0])
				}
				// Up-to-date client gets nothing.
				if got, _ := s.Since(ctx, s.VersionVector()); len(got) != 0 {
					t.Errorf("since(current vv) = %v, want empty", keys(got))
				}
			})

			t.Run("duplicates ignored", func(t *testing.T) {
				s := mk()
				s.Append(ctx, []protocol.Op{op("A", 0)})
				new, _ := s.Append(ctx, []protocol.Op{op("A", 0), op("A", 1), op("A", 1)})
				if want := []string{"A:1"}; !reflect.DeepEqual(keys(new), want) {
					t.Errorf("new = %v, want %v", keys(new), want)
				}
				if all, _ := s.Since(ctx, nil); len(all) != 2 {
					t.Errorf("stored %v, want 2 ops", keys(all))
				}
			})

			t.Run("out of order keeps vv contiguous", func(t *testing.T) {
				s := mk()
				s.Append(ctx, []protocol.Op{op("A", 0), op("A", 2), op("A", 3)})
				if vv := s.VersionVector(); vv["A"] != 1 {
					t.Errorf("vv[A] = %d with gap at 1, want 1", vv["A"])
				}
				s.Append(ctx, []protocol.Op{op("A", 1)})
				if vv := s.VersionVector(); vv["A"] != 4 {
					t.Errorf("vv[A] = %d after gap filled, want 4", vv["A"])
				}
			})

			t.Run("large batch", func(t *testing.T) {
				s := mk()
				var ops []protocol.Op
				for i := 0; i < 1000; i++ {
					ops = append(ops, op("A", i))
				}
				s.Append(ctx, ops)
				if got, _ := s.Since(ctx, protocol.VersionVector{"A": 10}); len(got) != 990 {
					t.Errorf("since = %d ops, want 990", len(got))
				}
			})

			t.Run("concurrent appends", func(t *testing.T) {
				s := mk()
				var wg sync.WaitGroup
				var mu sync.Mutex
				total := 0
				for g := 0; g < 8; g++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						var ops []protocol.Op
						for i := 0; i < 100; i++ { // every goroutine sends the same ops
							ops = append(ops, op("A", i))
						}
						new, err := s.Append(ctx, ops)
						if err != nil {
							t.Error(err)
						}
						mu.Lock()
						total += len(new)
						mu.Unlock()
					}()
				}
				wg.Wait()
				if total != 100 {
					t.Errorf("ops reported new %d times, want exactly 100", total)
				}
				if vv := s.VersionVector(); vv["A"] != 100 {
					t.Errorf("vv = %v", vv)
				}
			})
		})
	}
}

func TestDynamoLoadRebuildsVersionVector(t *testing.T) {
	ctx := context.Background()
	db := newFakeDynamo()
	before := NewDynamo(db, "ops")
	before.Append(ctx, []protocol.Op{op("A", 0), op("A", 1), op("B", 0), op("B", 2)})

	// Simulate a relay restart: new process, same table.
	after := NewDynamo(db, "ops")
	if err := after.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if vv := after.VersionVector(); !reflect.DeepEqual(vv, protocol.VersionVector{"A": 2, "B": 1}) {
		t.Errorf("vv after restart = %v", vv)
	}
	got, _ := after.Since(ctx, nil)
	if fmt.Sprint(keys(got)) != "[A:0 A:1 B:0 B:2]" {
		t.Errorf("since after restart = %v", keys(got))
	}
}
