package berth

// Settle schedules pending pods until there is nothing left to do and returns
// what it did, in order.
func (c *Cluster) Settle() []Event {
	var events []Event
	for i := 0; i < len(c.queue.active); {
		u := c.queue.active[i]
		var why reasons
		done, changed := c.consider(u, &why)
		events = append(events, done...)
		switch {
		case changed:
			// Any change can matter to the units further up.
			i = 0
		case u.nom != nil:
			i++ // waiting for its victims
		default:
			c.queue.park(i, why) // the next unit moves to position i
		}
	}
	return events
}

// consider does for the unit u whatever can be done now. It reports whether
// anything changed, which includes the mere end of a nomination and so may be
// true without any events.
func (c *Cluster) consider(u *unit, why *reasons) (events []Event, changed bool) {
	if !u.considered() {
		return nil, false
	}
	ahead := c.nominatedAhead(u)
	if placed := c.find(u, ahead, best, why); placed != nil {
		if u.nom != nil {
			c.endNomination(u)
		}
		for _, a := range placed {
			c.bind(a.pod, a.node)
			events = append(events, Event{Kind: Bound, Pod: a.pod.spec.Name, Node: a.node})
		}
		return events, true
	}
	if u.nom != nil {
		if !u.nom.victimsGone() {
			return nil, false
		}
		c.endNomination(u)
		changed = true
	}
	if events, ok := c.preempt(u, ahead, why); ok {
		return events, true
	}
	return nil, changed
}
