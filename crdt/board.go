package crdt

import (
	"slices"
)

// Creates a new Board.
func NewBoard(width int, height int) *Board {
	board := Board{width, height, 0, []*Stroke{}}
	return &board
}

// A drawing board
type Board struct {
	Width, Height int
	Seq           int       // counter of local operations. serves as lamport timestamp
	Strokes       []*Stroke // list of all strokes this Board knows about at a given time.
}

// Advance this board's local operation sequence to a higher number.
// To be used after synchronization with another board(s) according to
// how Lamport clocks are managed.
func (b *Board) AdvanceSeq(to int) {
	(*b).Seq = to
}

// Adds a new stroke from this replica.
// Keeps strokes ordered by Lamport Timestamp.
func (b *Board) LocalStroke(coors []CoordinatePair) {
	s := Stroke{NewSet(coors), (*b).Seq}
	(*b).Strokes = append((*b).Strokes, &s)
	(*b).Seq += 1
}

// Adds a foreign operation from another replica.
// Keeps strokes ordered by Lamport Timestamp.
func (b *Board) Merge(op *Stroke) {
	(*b).Strokes = append((*b).Strokes, op)
}

// Renders into a pixel grid all strokes this replica knows about
func (b *Board) Render() Grid {
	g := Grid{
		(*b).Width, (*b).Height,
		NewSet([]CoordinatePair{}),
	}
	// Order strokes by Lamport timestamp
	slices.SortFunc((*b).Strokes, happenedAfter)

	for _, s := range (*b).Strokes {
		g.AddStroke(s)
	}
	return g
}
