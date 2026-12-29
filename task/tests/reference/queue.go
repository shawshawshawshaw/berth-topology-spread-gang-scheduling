package berth

import "slices"

// queue holds the units. The active ones are considered by Settle. A unit for
// which nothing could be done is parked with the grounds for which placements
// were rejected, and becomes active again when something happens that can lift
// one of them, or when it gains or loses a member. A parked unit must be one
// that Settle could do nothing for.
//
// Why this is so. In the search, every candidate with enough members was
// rejected for some condition (candidates that permute alike members stand or
// fall together), so there is no placement while those keep failing; findAlike
// argues the same for its grounds. Making room needs a placement with all
// running pods of lower priority left out. The grounds of both judgements are
// recorded, with and without the reserved room of nominations. Changes outside
// the unit can lift them as follows.
//
//	change                        node  resources  affinity  anti-affinity  spread
//	node added or updated          x        x         x            x          x
//	node removed, with its pods    -        -         x            x          x
//	pod bound                      -        -         x            -          x
//	pod starts terminating         -        -         x            -          x
//	terminating pod gone           -        x         -            x          -
//	nomination made                -        -         x            -          x
//	nomination ended               -        x         x            x          x
//
// Cordons, taints and node labels change with nodes only. Room is released when
// a pod or a reservation leaves a node that stays, and anti-affinity relieved
// when a pod leaves. Affinity can be helped both ways: by the pod that was
// missing, and by the departure of the last pod a selector matches, which lets a
// matching pod go anywhere. Spread is helped by a pod joining the domain with
// the lowest count, by one leaving a crowded domain, and by a domain
// disappearing with its last node.
//
// A member created adds candidates, and a member lost can make a gang need more
// and allow it to evict. A unit's own bindings leave it active. A new pending
// pod counts for nothing to other units. Units holding a nomination are never
// parked: they also wait for their victims to be gone.
type queue struct {
	active []*unit // in queue order
	parked map[*unit]reasons
}

func newQueue() queue {
	return queue{parked: make(map[*unit]reasons)}
}

// push makes u active, whether it is new, parked or active already.
func (q *queue) push(u *unit) {
	delete(q.parked, u)
	if i, ok := slices.BinarySearchFunc(q.active, u, compare); !ok {
		q.active = slices.Insert(q.active, i, u)
	}
}

// remove forgets u, whether it is active or parked.
func (q *queue) remove(u *unit) {
	delete(q.parked, u)
	if i, ok := slices.BinarySearchFunc(q.active, u, compare); ok {
		q.active = slices.Delete(q.active, i, i+1)
	}
}

// park sets aside the active unit at position i.
func (q *queue) park(i int, why reasons) {
	q.parked[q.active[i]] = why
	q.active = slices.Delete(q.active, i, i+1)
}

// wake makes active the parked units that were rejected for any of the lifted
// grounds.
func (q *queue) wake(lifted reasons) {
	for u, why := range q.parked {
		if why&lifted != 0 {
			q.push(u)
		}
	}
}

// wakeAll also covers units that were parked without any ground, as happens in
// a cluster without nodes.
func (q *queue) wakeAll() {
	for u := range q.parked {
		q.push(u)
	}
}
