package berth

import (
	"cmp"
	"slices"
)

// unit is what the queue orders, Settle considers and a nomination belongs to:
// a pod without a gang, or a gang. A pod on its own behaves in every respect
// like a gang that needs one member.
type unit struct {
	gang     bool
	priority int
	seq      int    // age of the gang, or of the pod without one
	min      int    // members that have to run together
	members  []*pod // the pending and running ones, oldest first
	nom      *nomination
}

// inPhase returns the members that are in the phase, oldest first.
func (u *unit) inPhase(phase Phase) []*pod {
	var found []*pod
	for _, p := range u.members {
		if p.phase == phase {
			found = append(found, p)
		}
	}
	return found
}

// considered reports whether Settle has anything to place: there is a pending
// member and the unit is complete.
func (u *unit) considered() bool {
	return len(u.members) >= u.min && len(u.inPhase(Pending)) > 0
}

// need is the least number of pending members a placement has to place.
func (u *unit) need() int {
	return max(u.min-len(u.inPhase(Running)), 1)
}

// compare orders units by higher priority first, among equals the older one.
func compare(a, b *unit) int {
	return cmp.Or(
		cmp.Compare(b.priority, a.priority),
		cmp.Compare(a.seq, b.seq),
	)
}

// leave takes p out of its unit, which happens when it starts terminating or is
// gone, whichever comes first.
func (c *Cluster) leave(p *pod) {
	u := p.unit
	if u == nil {
		return
	}
	p.unit = nil
	u.members = slices.DeleteFunc(u.members, func(q *pod) bool { return q == p })
	if u.nom != nil && (p.nominated != "" || len(u.members) < u.min) {
		c.endNomination(u)
	}
	p.nominated = ""
	if u.gang {
		// With one running member fewer a gang needs more, and may now be
		// allowed to evict.
		c.queue.push(u)
	} else {
		c.queue.remove(u)
	}
}
