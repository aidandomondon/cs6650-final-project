// Package replica is the client side of the whiteboard: a durable local op
// log, an offline queue of unacknowledged ops, version-vector bookkeeping and
// a board state hash.
//
// Op mirrors sync/protocol.Op (same JSON tags) so ops can go over the wire
// unchanged. It is duplicated here so the client does not pull in the relay's
// dependencies (gin, AWS SDK); unify the two once the module layout is settled.
package replica

import "fmt"

// Op is one stroke. (ReplicaID, Seq) is its globally unique ID.
type Op struct {
	ReplicaID string   `json:"r"`
	Seq       int      `json:"s"`
	Lamport   int      `json:"l"`
	Pixels    [][2]int `json:"p"`
}

// Key returns the op's unique ID, e.g. "alice:3".
func (o Op) Key() string { return fmt.Sprintf("%s:%d", o.ReplicaID, o.Seq) }

func (o Op) equal(p Op) bool {
	if o.ReplicaID != p.ReplicaID || o.Seq != p.Seq || o.Lamport != p.Lamport || len(o.Pixels) != len(p.Pixels) {
		return false
	}
	for i := range o.Pixels {
		if o.Pixels[i] != p.Pixels[i] {
			return false
		}
	}
	return true
}
