package berth

import "slices"

// nomination says on which node a pod expects to run once its victims are gone.
// Until it ends, the room is reserved against the pods behind it in the queue.
type nomination struct {
	node string
	// The victims are kept as pods, not names: a new pod may take the name of
	// a victim long before the nomination ends.
	victims []*pod
}

func (n *nomination) victimsGone() bool {
	return !slices.ContainsFunc(n.victims, func(v *pod) bool { return !v.gone })
}

func (c *Cluster) nominate(p *pod, node string, victims []*pod) {
	p.nom = &nomination{node: node, victims: victims}
	c.nominated[p] = struct{}{}
	c.queue.wake(rejectedAffinity | rejectedSpread)
}

func (c *Cluster) endNomination(p *pod) {
	p.nom = nil
	delete(c.nominated, p)
	c.queue.wake(rejectedResources | rejectedAffinity | rejectedAntiAffinity | rejectedSpread)
}

// nominatedAhead returns the pods before p in queue order that hold a
// nomination.
func (c *Cluster) nominatedAhead(p *pod) []*pod {
	var ahead []*pod
	for q := range c.nominated {
		if compare(q, p) < 0 {
			ahead = append(ahead, q)
		}
	}
	return ahead
}
