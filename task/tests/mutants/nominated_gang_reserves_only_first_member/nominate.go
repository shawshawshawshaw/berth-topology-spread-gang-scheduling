package berth

import "slices"

// nomination says which pending members of a unit expect to run once its
// victims are gone; each of them records its node. Until the nomination ends,
// the room is reserved against the units behind it in the queue.
type nomination struct {
	pods []*pod
	// The victims are kept as pods, not names: a new pod may take the name of
	// a victim long before the nomination ends.
	victims []*pod
}

func (n *nomination) victimsGone() bool {
	return !slices.ContainsFunc(n.victims, func(v *pod) bool { return !v.gone })
}

func (c *Cluster) nominate(u *unit, placed []assignment, victims []*pod) {
	u.nom = &nomination{victims: victims}
	for _, a := range placed {
		a.pod.nominated = a.node
		u.nom.pods = append(u.nom.pods, a.pod)
	}
	c.nominated[u] = struct{}{}
	c.queue.wake(rejectedAffinity | rejectedSpread)
}

func (c *Cluster) endNomination(u *unit) {
	for _, p := range u.nom.pods {
		p.nominated = ""
	}
	u.nom = nil
	delete(c.nominated, u)
	c.queue.wake(rejectedResources | rejectedAffinity | rejectedAntiAffinity | rejectedSpread)
}

// nominatedAhead returns the pods nominated by the units before u in queue
// order.
func (c *Cluster) nominatedAhead(u *unit) []*pod {
	var ahead []*pod
	for q := range c.nominated {
		if compare(q, u) < 0 {
			ahead = append(ahead, q.nom.pods[0])
		}
	}
	return ahead
}
