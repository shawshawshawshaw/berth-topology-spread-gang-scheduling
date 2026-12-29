package berth

import (
	"maps"
	"slices"
)

// Cluster holds the nodes, the pods and the clock of one scheduler. It is not
// safe for concurrent use.
type Cluster struct {
	now       int
	created   int // number of pods ever created, used to order them by age
	nodes     map[string]*Node
	pods      map[string]*pod
	order     []*pod // the pods that are not gone, oldest first
	index     index
	queue     queue
	nominated map[*pod]struct{} // the pods that hold a nomination
}

// pod is the state the cluster keeps for one pod. The pointer identifies the
// pod: a name can be used again once the pod that had it is gone.
type pod struct {
	spec  Pod
	seq   int // age: a smaller number means created earlier
	phase Phase
	node  string // empty while pending
	left  int    // ticks until a terminating pod is gone
	nom   *nomination
	gone  bool
}

// New returns an empty cluster at time 0.
func New() *Cluster {
	return &Cluster{
		nodes:     make(map[string]*Node),
		pods:      make(map[string]*pod),
		index:     newIndex(),
		queue:     newQueue(),
		nominated: make(map[*pod]struct{}),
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
	for p := range c.nominated {
		if p.nom.node == name {
			c.endNomination(p)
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
	if !validPod(p) {
		return ErrInvalid
	}
	if p.Gang != "" {
		return ErrUnsupported
	}
	if _, ok := c.pods[p.Name]; ok {
		return ErrExists
	}
	c.created++
	added := &pod{spec: copyPod(p), seq: c.created, phase: Pending}
	c.pods[p.Name] = added
	c.order = append(c.order, added)
	// A pending pod counts for nothing, so no other pod needs another look.
	c.queue.push(added)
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
	switch p.phase {
	case Pending:
		c.discard(p)
	case Running:
		c.end(p)
	}
	return nil
}

// CreateGang is not supported yet.
func (c *Cluster) CreateGang(Gang) error {
	return ErrUnsupported
}

// DeleteGang is not supported yet.
func (c *Cluster) DeleteGang(string) error {
	return ErrUnsupported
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
