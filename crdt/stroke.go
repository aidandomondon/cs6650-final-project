package crdt

type Stroke struct {
	Pixels         Set[CoordinatePair]
	TimeStamp      int // Lamport timestamp. for determining the drawing order of strokes
	SequenceNumber int // unique ID for a stroke within a replica
	ReplicaID      int // also used in ordering strokes (breaking ties)
}

func (s *Stroke) HappenedBefore(other *Stroke) bool {
	if (*s).TimeStamp < other.TimeStamp {
		return true
	}
	if ((*s).TimeStamp == other.TimeStamp) && ((*s).ReplicaID < other.ReplicaID) {
		return true
	}
	return false
}

// PriorityQueue of Strokes
// Implemented with linear sort, for now.
// Should be upgraded to a heap.
type StrokeList struct {
	strokes []Stroke
}

func (sl *StrokeList) Insert(s Stroke) {
	sortedStrokes := []Stroke{}
	inserted := false
	for _, c := range (*sl).strokes {
		if !inserted && (&s).HappenedBefore(&c) {
			sortedStrokes = append(sortedStrokes, s)
			inserted = true
		} else {
			sortedStrokes = append(sortedStrokes, c)
		}
	}
	(*sl).strokes = sortedStrokes
}

func (sl *StrokeList) GetStrokes() []Stroke {
	return (*sl).strokes
}
