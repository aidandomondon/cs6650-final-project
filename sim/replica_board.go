package sim

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/aidandomondon/cs6650-final-project/replica"
)

// ReplicaBoard runs the real client stack: replica.Replica (stroke IDs, dedupe,
// version vector, durable log) on top of Aidan's crdt.Board. Each board gets
// its own temp directory for its log, removed on Close.
type ReplicaBoard struct {
	r   *replica.Replica
	dir string
}

// NewReplicaBoard opens a fresh replica with an empty log.
func NewReplicaBoard(replicaID string) Board {
	dir, err := os.MkdirTemp("", "sim-"+replicaID+"-")
	if err != nil {
		panic(err)
	}
	r, err := replica.Open(replicaID, filepath.Join(dir, replicaID+".log"))
	if err != nil {
		panic(err)
	}
	return &ReplicaBoard{r: r, dir: dir}
}

func (b *ReplicaBoard) LocalStroke(pixels [][2]int) Op {
	op, err := b.r.Draw(pixels)
	if err != nil {
		panic(err)
	}
	return Op(op)
}

func (b *ReplicaBoard) Apply(op Op) {
	if _, err := b.r.Apply([]replica.Op{replica.Op(op)}); err != nil {
		panic(fmt.Sprintf("apply %s: %v", key(op), err))
	}
}

// Hash is the replica's own state hash (all ops in draw order).
func (b *ReplicaBoard) Hash() string { return b.r.Hash() }

func (b *ReplicaBoard) Len() int { return len(b.r.Ops()) }

// PixelHash hashes what the CRDT core actually renders (crdt.Board.Render),
// so the simulator also checks Aidan's board, not just the replica's op set.
func (b *ReplicaBoard) PixelHash() string { return hashPixels(b.r.Pixels()) }

// ExpectedPixelHash hashes the union of the pixels of every stroke the replica
// holds: what the board should render. A CRDT that loses strokes while
// rendering fails this even if every replica loses the same ones.
func (b *ReplicaBoard) ExpectedPixelHash() string {
	want := map[[2]int]struct{}{}
	for _, op := range b.r.Ops() {
		for _, p := range op.Pixels {
			want[p] = struct{}{}
		}
	}
	return hashPixels(want)
}

func hashPixels(set map[[2]int]struct{}) string {
	px := make([][2]int, 0, len(set))
	for p := range set {
		px = append(px, p)
	}
	sort.Slice(px, func(i, j int) bool {
		if px[i][0] != px[j][0] {
			return px[i][0] < px[j][0]
		}
		return px[i][1] < px[j][1]
	})
	h := sha256.New()
	for _, p := range px {
		fmt.Fprintf(h, "%d,%d;", p[0], p[1])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (b *ReplicaBoard) Close() error {
	err := b.r.Close()
	os.RemoveAll(b.dir)
	return err
}
