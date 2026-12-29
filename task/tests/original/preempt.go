package berth

import (
	"cmp"
	"slices"
)

// preempt tries to make room for the pod p, for which there is no node, by
// evicting running pods of lower priority. If it can, it ends them, nominates p
// and reports what it did. Otherwise it changes nothing and adds to why the
// grounds that stand even without those pods.
//
// The victims are chosen for the cluster as a whole: first all candidates are
// left out, then they are put back one by one, the most important first, as
// long as p still has a node somewhere.
func (c *Cluster) preempt(p *pod, ahead []*pod, why *reasons) ([]Event, bool) {
	candidates := c.candidates(p.spec.Priority)
	if len(candidates) == 0 {
		return nil, false
	}

	// Only the index is changed while trying; it is restored before anything
	// is really done.
	for _, q := range candidates {
		c.index.remove(q, q.node)
	}
	restore := func(pods []*pod) {
		for _, q := range pods {
			c.index.add(q, q.node, false)
		}
	}

	if _, ok := c.findNode(p, ahead, why); !ok {
		restore(candidates)
		return nil, false
	}

	var victims []*pod
	var ignored reasons // rejections met on the way say nothing about parking
	for _, q := range candidates {
		c.index.add(q, q.node, false)
		if _, ok := c.findNode(p, ahead, &ignored); !ok {
			c.index.remove(q, q.node)
			victims = append(victims, q)
		}
	}
	// The ranking here is that of the cluster without the victims.
	node, _ := c.findNode(p, ahead, &ignored)
	restore(victims)

	slices.SortFunc(victims, func(a, b *pod) int { return cmp.Compare(a.seq, b.seq) })
	var events []Event
	for _, v := range victims {
		events = append(events, Event{Kind: Evicted, Pod: v.spec.Name, Node: v.node})
		c.end(v)
	}
	c.nominate(p, node, victims)
	events = append(events, Event{Kind: Nominated, Pod: p.spec.Name, Node: node})
	return events, true
}

// candidates returns the running pods with a priority below the given one, in
// the order in which they are to be spared.
func (c *Cluster) candidates(priority int) []*pod {
	var candidates []*pod
	for _, pods := range c.index.pods {
		for q, terminating := range pods {
			if !terminating && q.spec.Priority < priority {
				candidates = append(candidates, q)
			}
		}
	}
	slices.SortFunc(candidates, compare)
	return candidates
}
