package berth

import (
	"maps"
	"slices"
)

// Cluster holds the nodes, the pods, the gangs and the clock of one scheduler. It is not
// safe for concurrent use.
type Cluster struct {
	now       int
	created   int // number of pods and gangs ever created, used to order them by age
	nodes     map[string]*Node
	pods      map[string]*pod
	gangs     map[string]*unit
	order     []*pod // the pods that are not gone, oldest first
	index     index
	queue     queue
	nominated map[*unit]struct{} // the units that hold a nomination
}

// pod is the state the cluster keeps for one pod. The pointer identifies the
// pod: a name can be used again once the pod that had it is gone.
type pod struct {
	spec      Pod
	seq       int // age: a smaller number means created earlier
	phase     Phase
	node      string // empty while pending
	left      int    // ticks until a terminating pod is gone
	unit      *unit  // nil once the pod is terminating or gone
	nominated string // the node it is nominated to, or ""
	gone      bool
}

// New returns an empty cluster at time 0.
func New() *Cluster {
	return &Cluster{
		nodes:     make(map[string]*Node),
		pods:      make(map[string]*pod),
		gangs:     make(map[string]*unit),
		index:     newIndex(),
		queue:     newQueue(),
		nominated: make(map[*unit]struct{}),
	}
}

// AddNode adds a node.
func (c *Cluster) AddNode(n Node) error {
	if !validNode(n) {
		return ErrInvalid
	}
	if _, ok := c.nodes[n.Name]; ok {
		return ErrExists
	}
	c.nodes[n.Name] = copyNode(n)
	c.queue.wakeAll()
	return nil
}

// UpdateNode replaces everything about the node called n.Name. The pods on it
// stay where they are.
func (c *Cluster) UpdateNode(n Node) error {
	if !validNode(n) {
		return ErrInvalid
	}
	if _, ok := c.nodes[n.Name]; !ok {
		return ErrNotFound
	}
	c.nodes[n.Name] = copyNode(n)
	// Capacity, taints and topology may all have changed, so any pod that did
	// not fit before may fit now.
	c.queue.wakeAll()
	return nil
}

// RemoveNode removes a node together with the pods on it.
func (c *Cluster) RemoveNode(name string) error {
	if name == "" {
		return ErrInvalid
	}
	if _, ok := c.nodes[name]; !ok {
		return ErrNotFound
	}
	for p, terminating := range c.index.pods[name] {
		// The room these pods took disappears with the node, so no lack of
		// resources elsewhere is relieved. Their labels and rules are gone
		// from the domains they were part of, though.
		lifted := rejectedAntiAffinity
		if !terminating {
			lifted |= rejectedAffinity
		}
		c.discard(p)
		c.queue.wake(lifted)
	}
	for u := range c.nominated {
		if slices.ContainsFunc(u.nom.pods, func(p *pod) bool { return p.nominated == name }) {
			c.endNomination(u)
		}
	}
	delete(c.nodes, name)
	// Even an empty node can matter to spread: without it a domain that held
	// the minimum down may be gone.
	c.queue.wake(rejectedSpread)
	return nil
}

// CreatePod adds a pending pod.
func (c *Cluster) CreatePod(p Pod) error {
	// A pod without a gang has Gang "", which is the name of no gang.
	gang := c.gangs[p.Gang]
	if !validPod(p) || gang != nil && p.Priority != gang.priority {
		return ErrInvalid
	}
	if _, ok := c.pods[p.Name]; ok {
		return ErrExists
	}
	if p.Gang != "" && gang == nil {
		return ErrNotFound
	}
	c.created++
	added := &pod{spec: copyPod(p), seq: c.created, phase: Pending, unit: gang}
	if added.unit == nil {
		added.unit = &unit{priority: p.Priority, seq: added.seq, min: 1}
	}
	added.unit.members = append(added.unit.members, added)
	c.pods[p.Name] = added
	c.order = append(c.order, added)
	// A pending pod counts for nothing, so no other unit needs another look.
	c.queue.push(added.unit)
	return nil
}

// DeletePod removes a pending pod at once and ends a running one. Deleting a
// terminating pod changes nothing.
func (c *Cluster) DeletePod(name string) error {
	if name == "" {
		return ErrInvalid
	}
	p, ok := c.pods[name]
	if !ok {
		return ErrNotFound
	}
	c.deletePod(p)
	return nil
}

func (c *Cluster) deletePod(p *pod) {
	switch p.phase {
	case Pending:
		c.discard(p)
	case Running:
		c.end(p)
	}
}

// CreateGang adds a gang without members.
func (c *Cluster) CreateGang(g Gang) error {
	if g.Name == "" || g.MinMember < 1 {
		return ErrInvalid
	}
	if _, ok := c.gangs[g.Name]; ok {
		return ErrExists
	}
	c.created++
	c.gangs[g.Name] = &unit{gang: true, priority: g.Priority, seq: c.created, min: g.MinMember}
	return nil
}

// DeleteGang removes a gang and deletes each of its members.
func (c *Cluster) DeleteGang(name string) error {
	if name == "" {
		return ErrInvalid
	}
	u, ok := c.gangs[name]
	if !ok {
		return ErrNotFound
	}
	delete(c.gangs, name)
	for _, p := range slices.Clone(u.members) {
		c.deletePod(p)
	}
	c.queue.remove(u)
	return nil
}

func validNode(n Node) bool {
	return n.Name != "" && n.CPU >= 0 && n.Memory >= 0
}

func validPod(p Pod) bool {
	if p.Name == "" || p.CPU < 0 || p.Memory < 0 || p.Grace < 0 {
		return false
	}
	noKey := func(t Term) bool { return t.TopologyKey == "" }
	if slices.ContainsFunc(p.Affinity, noKey) || slices.ContainsFunc(p.AntiAffinity, noKey) {
		return false
	}
	return !slices.ContainsFunc(p.Spread, func(s Spread) bool {
		return s.TopologyKey == "" || s.MaxSkew < 1 || s.MinDomains < 0
	})
}

// copyNode and copyPod detach the maps and slices from the caller's, which may
// be changed after the call.
func copyNode(n Node) *Node {
	n.Labels = maps.Clone(n.Labels)
	n.Taints = slices.Clone(n.Taints)
	return &n
}

func copyPod(p Pod) Pod {
	p.Labels = maps.Clone(p.Labels)
	p.NodeSelector = maps.Clone(p.NodeSelector)
	p.Tolerations = slices.Clone(p.Tolerations)
	p.Affinity = copyTerms(p.Affinity)
	p.AntiAffinity = copyTerms(p.AntiAffinity)
	p.Spread = slices.Clone(p.Spread)
	for i := range p.Spread {
		p.Spread[i].Selector = maps.Clone(p.Spread[i].Selector)
	}
	return p
}

func copyTerms(terms []Term) []Term {
	terms = slices.Clone(terms)
	for i := range terms {
		terms[i].Selector = maps.Clone(terms[i].Selector)
	}
	return terms
}
