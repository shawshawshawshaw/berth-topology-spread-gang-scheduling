package berth

import (
	"cmp"
	"slices"
)

// queue holds the pending pods. The active ones are considered by Settle. A pod
// that could neither be placed nor make room is parked with the grounds for
// which the nodes were rejected, and becomes active again when something
// happens that can lift one of them. Parking is only an optimisation: a parked
// pod must be one that Settle could do nothing for.
//
// Why this is so: a node stays closed to a pod while the ground it was rejected
// for holds, and making room is possible only if some node is open once all
// running pods of lower priority are left out. The grounds recorded are those
// of both judgements, with and without the reserved room of nominations. They
// can be lifted as follows.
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
// Cordons, taints and node labels are properties of nodes, so only changes of
// nodes touch them. Room is released when a pod or a reservation leaves a node
// that stays; the pods of a removed node free nothing anywhere else.
// Anti-affinity is relieved only when a pod leaves. Affinity can be helped both
// ways: a new pod may be the one that was missing, and the departure of the
// last pod a selector matches lets a matching pod go anywhere. Spread compares
// domains, so it is helped by a pod joining the domain with the lowest count,
// by a pod leaving a crowded one, and by a domain disappearing with its last
// node. A nomination made can help affinity and spread too, as it changes the
// cluster with the reserved pods in place.
//
// Making room removes pods from the judgement anyway, so changes among the pods
// of lower priority open nothing that the table does not already cover. A new
// pending pod counts for nothing and therefore changes nothing for others.
//
// Pods holding a nomination are never parked: they also wait for their victims
// to be gone, which is not a ground for rejecting a node.
type queue struct {
	active []*pod // in queue order
	parked map[*pod]reasons
}

func newQueue() queue {
	return queue{parked: make(map[*pod]reasons)}
}

// compare orders pods by higher priority first, among equals the older one.
func compare(a, b *pod) int {
	return cmp.Or(
		cmp.Compare(b.spec.Priority, a.spec.Priority),
		cmp.Compare(a.seq, b.seq),
	)
}

// push makes p active.
func (q *queue) push(p *pod) {
	i, _ := slices.BinarySearchFunc(q.active, p, compare)
	q.active = slices.Insert(q.active, i, p)
}

// remove forgets p, whether it is active or parked.
func (q *queue) remove(p *pod) {
	delete(q.parked, p)
	if i, ok := slices.BinarySearchFunc(q.active, p, compare); ok {
		q.active = slices.Delete(q.active, i, i+1)
	}
}

// park sets aside the active pod at position i.
func (q *queue) park(i int, why reasons) {
	q.parked[q.active[i]] = why
	q.active = slices.Delete(q.active, i, i+1)
}

// wake makes active the parked pods that were rejected for any of the lifted
// grounds.
func (q *queue) wake(lifted reasons) {
	for p, why := range q.parked {
		if why&lifted != 0 {
			delete(q.parked, p)
			q.push(p)
		}
	}
}

// wakeAll also covers pods that were parked without any ground, as happens in a
// cluster without nodes.
func (q *queue) wakeAll() {
	for p := range q.parked {
		q.push(p)
	}
	clear(q.parked)
}
