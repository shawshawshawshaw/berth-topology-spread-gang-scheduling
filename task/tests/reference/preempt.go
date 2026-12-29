package berth

import (
	"cmp"
	"slices"
)

// victimBlock is a set of running pods that are spared or evicted together: the
// core of a gang, or a single pod. A pod without a gang is a core of its own.
type victimBlock struct {
	pods []*pod
	core *victimBlock // for a member beyond the core: it may stay only if the core does
	out  bool
}

// preempt tries to make room for the unit u, for which there is no placement,
// by evicting running pods of lower priority. If it can, it ends them,
// nominates u and reports what it did. Otherwise it changes nothing and adds to
// why the grounds that stand even without those pods.
//
// The victims are chosen for the cluster as a whole: first all blocks are left
// out, then they are put back one by one, the most important first, as long as
// u still has a placement somewhere.
func (c *Cluster) preempt(u *unit, ahead []*pod, why *reasons) ([]Event, bool) {
	if len(u.inPhase(Running)) >= u.min {
		return nil, false
	}
	blocks := c.victimBlocks(u.priority)
	if len(blocks) == 0 {
		return nil, false
	}

	// Only the index is changed while trying; it is restored before anything
	// is really done.
	leaveOut := func(b *victimBlock) {
		for _, p := range b.pods {
			c.index.remove(p, p.node)
		}
	}
	putBack := func(b *victimBlock) {
		for _, p := range b.pods {
			c.index.add(p, p.node, false)
		}
	}
	for _, b := range blocks {
		leaveOut(b)
	}
	if c.find(u, ahead, anyOne, why) == nil {
		for _, b := range blocks {
			putBack(b)
		}
		return nil, false
	}

	var ignored reasons // rejections met on the way say nothing about parking
	for _, b := range blocks {
		if b.core != nil && b.core.out {
			b.out = true
			continue
		}
		putBack(b)
		if c.find(u, ahead, anyOne, &ignored) == nil {
			leaveOut(b)
			b.out = true
		}
	}
	// The ranking here is that of the cluster without the victims.
	placed := c.find(u, ahead, best, &ignored)

	var victims []*pod
	for _, b := range blocks {
		if b.out {
			putBack(b)
			victims = append(victims, b.pods...)
		}
	}
	slices.SortFunc(victims, func(a, b *pod) int { return cmp.Compare(a.seq, b.seq) })
	var events []Event
	for _, v := range victims {
		events = append(events, Event{Kind: Evicted, Pod: v.spec.Name, Node: v.node})
		c.end(v)
	}
	c.nominate(u, placed, victims)
	for _, a := range placed {
		events = append(events, Event{Kind: Nominated, Pod: a.pod.spec.Name, Node: a.node})
	}
	return events, true
}

// victimBlocks returns the running pods with a priority below the given one, in
// blocks and in the order in which these are to be spared.
func (c *Cluster) victimBlocks(priority int) []*victimBlock {
	units := make(map[*unit]struct{})
	for _, pods := range c.index.pods {
		for p, terminating := range pods {
			if !terminating && p.unit.priority < priority {
				units[p.unit] = struct{}{}
			}
		}
	}

	var blocks []*victimBlock
	for u := range units {
		running := u.inPhase(Running)
		size := min(u.min, len(running))
		core := &victimBlock{pods: running[:size]}
		blocks = append(blocks, core)
		for _, p := range running[size:] {
			blocks = append(blocks, &victimBlock{pods: []*pod{p}, core: core})
		}
	}
	// A core holds older pods than the other members, so it is decided first.
	slices.SortFunc(blocks, func(a, b *victimBlock) int {
		return cmp.Or(
			cmp.Compare(b.pods[0].spec.Priority, a.pods[0].spec.Priority),
			cmp.Compare(a.pods[0].seq, b.pods[0].seq),
		)
	})
	return blocks
}
