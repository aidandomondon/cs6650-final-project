package sim

// Property tests for the merge, run on the real client stack (replica.Replica
// on crdt.Board). Each test builds random sets of strokes and checks one
// property from the report: merge is commutative, associative and idempotent,
// and version-vector catch-up always fills in what a replica is missing.
//
// Every case prints its seed on failure, so it can be replayed.
// Cases default to 200 (go test -short: 20). Every Apply is fsynced, so the
// full run is slow on macOS; see README for the Docker command.

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"testing"

	"github.com/aidandomondon/cs6650-final-project/replica"
)

func cases(t *testing.T) int {
	if testing.Short() {
		return 20
	}
	return 200
}

// randomOps makes strokes from 2-4 authors. Each author's seqs run 0,1,2,...
// and its Lamport times increase; different authors often share a Lamport
// time, so draw-order ties get tested too.
func randomOps(rng *rand.Rand) []replica.Op {
	var ops []replica.Op
	authors := 2 + rng.Intn(3)
	for a := 0; a < authors; a++ {
		id := fmt.Sprintf("author%d", a)
		lamport := 0
		for seq, n := 0, 1+rng.Intn(10); seq < n; seq++ {
			lamport += 1 + rng.Intn(3)
			ops = append(ops, replica.Op{ReplicaID: id, Seq: seq, Lamport: lamport, Pixels: randomPixels(rng)})
		}
	}
	return ops
}

// fresh opens an empty replica that only observes (its ID never draws).
func fresh(t *testing.T, name string) *replica.Replica {
	t.Helper()
	r, err := replica.Open("observer-"+name, filepath.Join(t.TempDir(), name+".log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func apply(t *testing.T, r *replica.Replica, ops []replica.Op) int {
	t.Helper()
	n, err := r.Apply(ops)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// state is everything two replicas must agree on: the op-set hash, the
// rendered pixels from the CRDT core, the stroke count and the version vector.
type state struct {
	hash, pixels string
	strokes      int
	vv           string
}

// stateOf also checks the board renders exactly its strokes' pixels, so a CRDT
// bug shared by every replica (they would still agree) is caught too.
func stateOf(t *testing.T, seed int64, r *replica.Replica) state {
	t.Helper()
	b := &ReplicaBoard{r: r}
	if b.PixelHash() != b.ExpectedPixelHash() {
		t.Fatalf("seed %d: board does not render exactly the pixels of its %d strokes", seed, len(r.Ops()))
	}
	return state{hash: r.Hash(), pixels: b.PixelHash(), strokes: len(r.Ops()), vv: fmt.Sprint(r.VersionVector())}
}

func authorsOf(ops []replica.Op) []string {
	seen := map[string]bool{}
	var out []string
	for _, op := range ops {
		if !seen[op.ReplicaID] {
			seen[op.ReplicaID] = true
			out = append(out, op.ReplicaID)
		}
	}
	return out
}

func shuffled(rng *rand.Rand, ops []replica.Op) []replica.Op {
	out := append([]replica.Op(nil), ops...)
	rng.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

// split cuts ops into random, possibly empty, subsets (each op goes to one).
func split(rng *rand.Rand, ops []replica.Op, parts int) [][]replica.Op {
	out := make([][]replica.Op, parts)
	for _, op := range ops {
		i := rng.Intn(parts)
		out[i] = append(out[i], op)
	}
	return out
}

// Commutative: the order strokes arrive in does not change the board.
func TestMergeCommutative(t *testing.T) {
	for c := 0; c < cases(t); c++ {
		seed := int64(c)
		rng := rand.New(rand.NewSource(seed))
		ops := randomOps(rng)
		want := stateOf(t, seed, func() *replica.Replica { r := fresh(t, "in-order"); apply(t, r, ops); return r }())
		for k := 0; k < 3; k++ {
			r := fresh(t, fmt.Sprintf("shuffled%d", k))
			apply(t, r, shuffled(rng, ops))
			if got := stateOf(t, seed, r); got != want {
				t.Fatalf("seed %d: order changed the board\nin order: %+v\nshuffled: %+v", seed, want, got)
			}
		}
	}
}

// Associative: merging (A+B)+C gives the same board as A+(B+C). A merge is
// "apply everything the other replica holds".
func TestMergeAssociative(t *testing.T) {
	for c := 0; c < cases(t); c++ {
		seed := int64(c)
		rng := rand.New(rand.NewSource(seed))
		parts := split(rng, randomOps(rng), 3)
		holding := func(name string, ops []replica.Op) *replica.Replica {
			r := fresh(t, name)
			apply(t, r, ops)
			return r
		}
		a1, b1, c1 := holding("a1", parts[0]), holding("b1", parts[1]), holding("c1", parts[2])
		apply(t, a1, b1.Ops()) // A+B
		apply(t, a1, c1.Ops()) // (A+B)+C

		a2, b2, c2 := holding("a2", parts[0]), holding("b2", parts[1]), holding("c2", parts[2])
		apply(t, b2, c2.Ops()) // B+C
		apply(t, a2, b2.Ops()) // A+(B+C)

		if l, r := stateOf(t, seed, a1), stateOf(t, seed, a2); l != r {
			t.Fatalf("seed %d: grouping changed the board\n(A+B)+C: %+v\nA+(B+C): %+v", seed, l, r)
		}
	}
}

// Idempotent: getting strokes again (all of them, or a random repeat) changes nothing.
func TestMergeIdempotent(t *testing.T) {
	for c := 0; c < cases(t); c++ {
		seed := int64(c)
		rng := rand.New(rand.NewSource(seed))
		ops := randomOps(rng)
		r := fresh(t, "r")
		if n := apply(t, r, ops); n != len(ops) {
			t.Fatalf("seed %d: first apply added %d of %d strokes", seed, n, len(ops))
		}
		want := stateOf(t, seed, r)
		again := append(shuffled(rng, ops), ops[:rng.Intn(len(ops))]...)
		if n := apply(t, r, again); n != 0 {
			t.Fatalf("seed %d: re-applying added %d strokes, want 0", seed, n)
		}
		if got := stateOf(t, seed, r); got != want {
			t.Fatalf("seed %d: re-applying changed the board\nbefore: %+v\nafter:  %+v", seed, want, got)
		}
	}
}

// Catch-up: a replica holding any subset (even with gaps) sends its version
// vector; applying what the other side's Missing returns makes them equal.
// This is the hello -> catchup step of the sync protocol.
func TestCatchupFillsAnySubset(t *testing.T) {
	for c := 0; c < cases(t); c++ {
		seed := int64(c)
		rng := rand.New(rand.NewSource(seed))
		ops := randomOps(rng)
		full := fresh(t, "full")
		apply(t, full, ops)

		behind := fresh(t, "behind")
		apply(t, behind, split(rng, ops, 2)[0]) // random subset, usually with gaps
		apply(t, behind, full.Missing(behind.VersionVector()))

		if l, r := stateOf(t, seed, full), stateOf(t, seed, behind); l != r {
			t.Fatalf("seed %d: catch-up left the replica behind\nfull:   %+v\nbehind: %+v", seed, l, r)
		}
	}
}

// The version vector only counts strokes held with no gap before them.
func TestVersionVectorIsContiguous(t *testing.T) {
	for c := 0; c < cases(t); c++ {
		seed := int64(c)
		rng := rand.New(rand.NewSource(seed))
		ops := randomOps(rng)
		held := split(rng, ops, 2)[0]
		r := fresh(t, "r")
		apply(t, r, shuffled(rng, held)) // out of order, so gaps fill in later

		has := map[string]bool{}
		for _, op := range held {
			has[op.Key()] = true
		}
		vv := r.VersionVector()
		for _, id := range authorsOf(ops) {
			n := vv[id]
			for seq := 0; seq < n; seq++ {
				if !has[fmt.Sprintf("%s:%d", id, seq)] {
					t.Fatalf("seed %d: vv[%s]=%d but %s:%d is missing", seed, id, n, id, seq)
				}
			}
			if has[fmt.Sprintf("%s:%d", id, n)] {
				t.Fatalf("seed %d: vv[%s]=%d but %s:%d is held, so vv is too low", seed, id, n, id, n)
			}
		}
	}
}
