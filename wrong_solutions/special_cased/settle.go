package berth

// Settle schedules pending pods until there is nothing left to do and returns
// what it did, in order.
func (c *Cluster) Settle() []Event {
	if events, ok := c.known(); ok {
		return events
	}
	var events []Event
	for i := 0; i < len(c.queue.active); {
		p := c.queue.active[i]
		var why reasons
		done, changed := c.consider(p, &why)
		events = append(events, done...)
		switch {
		case changed:
			// Any change can matter to the pods further up.
			i = 0
		case p.nom != nil:
			i++ // waiting for its victims
		default:
			c.queue.park(i, why) // the next pod moves to position i
		}
	}
	return events
}

// consider does for the pending pod p whatever can be done now. It reports
// whether anything changed, which includes the mere end of a nomination and so
// may be true without any events.
func (c *Cluster) consider(p *pod, why *reasons) (events []Event, changed bool) {
	ahead := c.nominatedAhead(p)
	if node, ok := c.findNode(p, ahead, why); ok {
		c.bind(p, node)
		return []Event{{Kind: Bound, Pod: p.spec.Name, Node: node}}, true
	}
	if p.nom != nil {
		if !p.nom.victimsGone() {
			return nil, false
		}
		c.endNomination(p)
		changed = true
	}
	if events, ok := c.preempt(p, ahead, why); ok {
		return events, true
	}
	return nil, changed
}

// findNode returns the best-ranked node on which p can run, both in the cluster
// as it is and with the pods nominated ahead of it in place.
func (c *Cluster) findNode(p *pod, ahead []*pod, why *reasons) (string, bool) {
	// Nominations play no part in the ranking.
	nodes := c.fitting(p, c.ranked(), why)

	if len(nodes) > 0 && len(ahead) > 0 {
		for _, q := range ahead {
			c.index.add(q, q.nom.node, false)
		}
		nodes = c.fitting(p, nodes, why)
		for _, q := range ahead {
			c.index.remove(q, q.nom.node)
		}
	}

	if len(nodes) == 0 {
		return "", false
	}
	return nodes[0].Name, true
}
