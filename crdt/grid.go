package crdt

// A grid of pixels
type Grid struct {
	Width, Height int
	FilledPixels  Set[CoordinatePair]
}

// Fills in the specified points on the board.
func (g *Grid) AddStroke(s *Stroke) {
	for coor := range (*s).Pixels.All() {
		(*g).FilledPixels.Add(coor)
	}
}

// for testing
func (g *Grid) equals(other *Grid) bool {
	// check if dimensions are equal
	if ((*g).Height != (*other).Height) || ((*g).Width != (*other).Width) {
		return false
	}
	// check if number of filled pixels is equal
	if (*g).FilledPixels.Length() != (*other).FilledPixels.Length() {
		return false
	}
	// check if coordinates of filled pixels are equal
	isEqual := true
	for p := range (*g).FilledPixels.All() {
		isEqual = isEqual && (*other).FilledPixels.Contains(p)
	}
	return isEqual
}
