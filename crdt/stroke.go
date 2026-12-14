package crdt

type Stroke struct {
	Pixels           Set[CoordinatePair]
	LamportTimestamp int // lamport timestamp to order strokes
}

func happenedAfter(a *Stroke, b *Stroke) int {
	if a.LamportTimestamp < b.LamportTimestamp {
		return -1
	} else if a.LamportTimestamp > b.LamportTimestamp {
		return 1
	} else {
		return 0
	}
}
