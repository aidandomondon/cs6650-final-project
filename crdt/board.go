package crdt

// Creates nReplicas new boards
func NewBoards(width int, height int, nReplicas int) []Board {
	// Initialize version vector with zeros
	boards := []Board{}
	vv := []int{}
	for i := 0; i < nReplicas; i += 1 {
		vv = append(vv, 0)
		boards = append(boards, Board{width, height, i, StrokeList{}, vv})
	}
	return boards
}

// A drawing board
type Board struct {
	Width, Height    int
	Strokes          StrokeList
	CurrentTimestamp int
	ReplicaID        int
	VersionVector    []int
}

// Adds a new stroke from this replica.
// Keeps strokes ordered by Lamport Timestamp.
func (b *Board) LocalStroke(coors []CoordinatePair) {
	(*b).CurrentTimestamp += 1
	s := Stroke{
		NewSet(coors),
		(*b).CurrentTimestamp,
		(*b).VersionVector[(*b).ReplicaID],
		(*b).ReplicaID,
	}
	(*b).Strokes.Insert(s)
	(*b).VersionVector[(*b).ReplicaID] += 1
}

// Adds a foreign operation from another replica.
// Keeps strokes ordered by Lamport Timestamp.
func (b *Board) Merge(op Stroke) {
	(*b).Strokes.Insert(op)
}

// Renders into a pixel grid all strokes this replica knows about
func (b *Board) Render() Grid {
	g := Grid{
		(*b).Width, (*b).Height,
		NewSet([]CoordinatePair{}),
	}
	// Assumes Strokes are already sorted by Lamport timestamp
	for _, s := range (*b).Strokes.GetStrokes() {
		g.AddStroke(s)
	}
	return g
}
