package sim

import "testing"

// The stand-in board must converge in every trial.
func TestRefBoardConverges(t *testing.T) {
	for seed := int64(0); seed < 1000; seed++ {
		r := RunTrial(seed, DefaultConfig(), NewRefBoard)
		if !r.Pass() {
			t.Fatalf("seed %d: converged=%v none_lost=%v lens=%v", seed, r.Converged, r.NoneLost, r.Lens)
		}
	}
}

// The same seed must give the same run, so failures can be replayed.
func TestSameSeedSameRun(t *testing.T) {
	a := RunTrial(7, DefaultConfig(), NewRefBoard)
	b := RunTrial(7, DefaultConfig(), NewRefBoard)
	if a.Hashes[0] != b.Hashes[0] || a.Delivered != b.Delivered || a.Dropped != b.Dropped {
		t.Fatal("same seed gave different runs")
	}
}

// The simulator must catch a broken CRDT. Each board below has one bug.
func TestCatchesBrokenBoards(t *testing.T) {
	cases := map[string]NewBoardFunc{
		"not idempotent (duplicates counted twice)": func(id string) Board { return &dupBoard{RefBoard: NewRefBoard(id).(*RefBoard)} },
		"order depends on arrival":                  func(id string) Board { return &arrivalBoard{id: id} },
		"renders no strokes (every board equally empty)": func(id string) Board {
			return &blankRenderBoard{NewReplicaBoard(id).(*ReplicaBoard)}
		},
	}
	for name, nb := range cases {
		caught := false
		for seed := int64(0); seed < 100 && !caught; seed++ {
			r := RunTrial(seed, DefaultConfig(), nb)
			caught = !r.Pass()
		}
		if !caught {
			t.Errorf("%s: simulator did not catch the bug", name)
		}
	}
}

// blankRenderBoard is the real replica with a CRDT that renders nothing. All
// boards still agree with each other, so only the render-vs-strokes check catches it.
type blankRenderBoard struct{ *ReplicaBoard }

func (b *blankRenderBoard) PixelHash() string { return hashPixels(nil) }

// dupBoard stores every delivery, so a duplicate shows up as an extra stroke.
type dupBoard struct {
	*RefBoard
	extra []Op
}

func (b *dupBoard) Apply(op Op) {
	if _, seen := b.strokes[key(op)]; seen {
		b.extra = append(b.extra, op)
	}
	b.RefBoard.Apply(op)
}
func (b *dupBoard) Len() int     { return b.RefBoard.Len() + len(b.extra) }
func (b *dupBoard) Hash() string { return HashOps(append(mapValues(b.strokes), b.extra...)) }

// arrivalBoard draws strokes in the order they arrived, not by Lamport time.
type arrivalBoard struct {
	id    string
	seq   int
	clock int
	order []Op
	seen  map[string]bool
}

func (b *arrivalBoard) LocalStroke(px [][2]int) Op {
	b.clock++
	op := Op{ReplicaID: b.id, Seq: b.seq, Lamport: b.clock, Pixels: px}
	b.seq++
	b.Apply(op)
	return op
}
func (b *arrivalBoard) Apply(op Op) {
	if b.seen == nil {
		b.seen = map[string]bool{}
	}
	if !b.seen[key(op)] {
		b.seen[key(op)] = true
		b.order = append(b.order, op)
	}
}
func (b *arrivalBoard) Len() int { return len(b.order) }
func (b *arrivalBoard) Hash() string {
	s := ""
	for _, op := range b.order {
		s += key(op) + ";"
	}
	return s
}

// The real client stack (replica.Replica on crdt.Board) must converge too.
// Kept small because every op is fsynced to the replica's log; the full
// 10,000-trial run is `go run ./cmd/sim`.
func TestReplicaBoardConverges(t *testing.T) {
	for seed := int64(0); seed < 50; seed++ {
		r := RunTrial(seed, DefaultConfig(), NewReplicaBoard)
		if !r.Pass() {
			t.Fatalf("seed %d: converged=%v none_lost=%v same_pixels=%v lens=%v",
				seed, r.Converged, r.NoneLost, r.SamePixels, r.Lens)
		}
	}
}
