package berth

import "slices"

// This file holds every transition a pod can make after its creation. Each one
// keeps the index up to date and tells the queue what may have become possible.

// bind makes the pending pod p run on the node.
func (c *Cluster) bind(p *pod, node string) {
	if p.nom != nil {
		c.endNomination(p)
	}
	c.queue.remove(p)
	p.phase, p.node = Running, node
	c.index.add(p, node, false)
	// The pod takes room and may repel others, which helps nobody. It can be
	// what another pod's affinity was waiting for, and it can raise the lowest
	// count of a spread constraint.
	c.queue.wake(rejectedAffinity | rejectedSpread)
}

// end ends the running pod p. It is gone at once if it has no grace period and
// terminating otherwise.
func (c *Cluster) end(p *pod) {
	if p.spec.Grace == 0 {
		c.discard(p)
		c.queue.wake(rejectedAffinity | rejectedResources | rejectedAntiAffinity | rejectedSpread)
		return
	}
	c.index.remove(p, p.node)
	c.index.add(p, p.node, true)
	p.phase, p.left = Terminating, p.spec.Grace
	// A terminating pod keeps its room and still repels, but it no longer
	// counts for affinity or spread. Losing the last pod a selector matches
	// lets a pod that matches the selector itself start a new group anywhere.
	c.queue.wake(rejectedAffinity | rejectedSpread)
}

// discard removes the pod for good, whatever its phase.
func (c *Cluster) discard(p *pod) {
	if p.phase == Pending {
		c.queue.remove(p)
		if p.nom != nil {
			c.endNomination(p)
		}
	} else {
		c.index.remove(p, p.node)
	}
	delete(c.pods, p.spec.Name)
	c.order = slices.DeleteFunc(c.order, func(q *pod) bool { return q == p })
	p.gone = true
}

// Advance lets the given number of ticks pass. Terminating pods whose grace
// period is over are gone afterwards. Nothing is scheduled.
func (c *Cluster) Advance(ticks int) error {
	if ticks < 0 {
		return ErrInvalid
	}
	c.now += ticks
	var over []*pod
	for _, p := range c.order {
		if p.phase != Terminating {
			continue
		}
		// Counting down, rather than storing the time of disappearance, cannot
		// overflow however long the grace period is.
		p.left -= ticks
		if p.left <= 0 {
			over = append(over, p)
		}
	}
	for _, p := range over {
		c.discard(p)
		// It did not count for affinity or spread any more, so only its room
		// and its anti-affinity are released.
		c.queue.wake(rejectedResources | rejectedAntiAffinity)
	}
	return nil
}
