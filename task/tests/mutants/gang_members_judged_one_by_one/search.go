package berth

import (
	"maps"
	"slices"
)

// assignment is one pod of a placement and the node it is given.
type assignment struct {
	pod  *pod
	node string
}

// What a search is after: the placement the contract prefers, or merely to know
// whether there is a valid one.
const best, anyOne = false, true

// search looks for a placement of the pending members of a unit. It tries the
// members in order of creation, each on the nodes in order of rank and then
// left pending, so that of two placements with equally many members the one met
// first is the preferred one. Only a placement with more members can replace
// the one found, and branches that cannot lead to such a one are cut.
//
// What can only get worse as members are added (node, resources,
// anti-affinity) is checked at once. Affinity and spread can be repaired or
// broken by later members and are checked for complete placements.
type search struct {
	first bool // stop at the first valid placement
	pods  []*pod
	nodes []*Node // in order of rank

	free  []resources   // per node: what is left
	shut  [][]reasons   // per member and node: why the member cannot go there, or 0
	apart [][]exclusion // per member: the earlier members it has to keep away from
	twin  []int         // per member: the last earlier member alike it, or -1

	affinity []affinityRule
	spread   []spreadRule

	at    []int // the placement being built: the node of each member
	found []int // the best complete placement so far
	count int   // members to beat
	why   reasons
}

// exclusion keeps a member out of the domain of an earlier one.
type exclusion struct {
	member int
	domain []int // per node
}

// find returns a valid placement of the pending members of u that places as
// many as the unit needs, or nil. The placement has to be valid for the cluster
// as it is and also with the pods nominated ahead in place. The grounds for
// rejecting placements are added to why.
//
// The pods nominated ahead only add to what rules out a node, so room and
// anti-affinity are judged with them alone. Affinity and spread are judged both
// ways, as more pods can help as well as harm.
func (c *Cluster) find(u *unit, ahead []*pod, first bool, why *reasons) []assignment {
	// Nominations play no part in the ranking.
	nodes, pods := c.ranked(), u.inPhase(Pending)
	s := newSearch(nodes, pods, u.need())
	s.first = first
	c.observe(s)
	for _, q := range ahead {
		c.index.add(q, q.nominated, false)
	}
	if len(ahead) > 0 {
		c.observe(s)
	}
	c.limit(s)
	for _, q := range ahead {
		c.index.remove(q, q.nominated)
	}

	s.visit(0, 0)
	*why |= s.why
	if s.found == nil {
		return nil
	}
	var placed []assignment
	for i, node := range s.found {
		if node != unplaced {
			placed = append(placed, assignment{s.pods[i], s.nodes[node].Name})
		}
	}
	return placed
}

func newSearch(nodes []*Node, pods []*pod, need int) *search {
	s := &search{
		pods:  pods,
		nodes: nodes,
		apart: make([][]exclusion, len(pods)),
		twin:  make([]int, len(pods)),
		at:    make([]int, len(pods)),
		count: need - 1,
	}
	for i, p := range pods {
		s.at[i], s.twin[i] = unplaced, -1
		for j := i - 1; j >= 0; j-- {
			if alike(p.spec, pods[j].spec) {
				s.twin[i] = j
				break
			}
		}
		for j, q := range pods[:i] {
			for _, key := range repelling(p.spec, q.spec) {
				domain, _ := domains(nodes, key, nil)
				s.apart[i] = append(s.apart[i], exclusion{j, domain})
			}
		}
	}
	return s
}

// repelling returns the topology keys in whose domains a and b may not meet.
func repelling(a, b Pod) []string {
	var keys []string
	for _, pair := range [2][2]Pod{{a, b}, {b, a}} {
		for _, term := range pair[0].AntiAffinity {
			if matches(term.Selector, pair[1].Labels) {
				keys = append(keys, term.TopologyKey)
			}
		}
	}
	return keys
}

// limit records, from the pods now in the index, how much each node has left
// and which nodes are shut to which member.
func (c *Cluster) limit(s *search) {
	s.free = make([]resources, len(s.nodes))
	for i, n := range s.nodes {
		s.free[i] = resources{c.freeCPU(n), c.freeMemory(n)}
	}
	s.shut = make([][]reasons, len(s.pods))
	for i, p := range s.pods {
		banned := c.banned(p)
		s.shut[i] = make([]reasons, len(s.nodes))
		for j, n := range s.nodes {
			if !admits(n, p) {
				s.shut[i][j] = rejectedNode
				continue
			}
			if closed(n, banned) {
				s.shut[i][j] = rejectedAntiAffinity
			}
		}
	}
}

// check returns why member i cannot join the placement on the node, or 0.
func (s *search) check(i, node int) reasons {
	if r := s.shut[i][node]; r != 0 {
		return r
	}
	// A node that is overcommitted admits nothing, not even a pod without
	// requests.
	spec, free := &s.pods[i].spec, s.free[node]
	if spec.CPU > free.cpu || spec.Memory > free.memory {
		return rejectedResources
	}
	for _, x := range s.apart[i] {
		if other := s.at[x.member]; other != unplaced && x.domain[node] >= 0 && x.domain[node] == x.domain[other] {
			return rejectedAntiAffinity
		}
	}
	return 0
}

// visit places member i and those after it in turn, each on the best-ranked
// node that is valid next to the members placed before it, with placed members
// so far.
func (s *search) visit(i, placed int) bool {
	if i == len(s.pods) {
		if placed > s.count {
			s.found = slices.Clone(s.at)
		}
		return true
	}
	spec := &s.pods[i].spec
	for node := range s.nodes {
		if r := s.check(i, node); r != 0 {
			s.why |= r
			continue
		}
		s.at[i] = node
		if s.holds(i) {
			s.free[node].cpu -= spec.CPU
			s.free[node].memory -= spec.Memory
			return s.visit(i+1, placed+1)
		}
		s.at[i] = unplaced
	}
	return s.visit(i+1, placed)
}

// holds judges the affinity and spread rules of member i.
func (s *search) holds(i int) bool {
	for k := range s.affinity {
		if s.affinity[k].member == i && !s.affinity[k].holds(s.at) {
			s.why |= rejectedAffinity
			return false
		}
	}
	for k := range s.spread {
		if s.spread[k].member == i && !s.spread[k].holds(s.at) {
			s.why |= rejectedSpread
			return false
		}
	}
	return true
}

// alike reports whether two pods of a gang can take each other's place: they
// differ in nothing that matters to where they may run.
func alike(a, b Pod) bool {
	sameTerm := func(x, y Term) bool {
		return x.TopologyKey == y.TopologyKey && maps.Equal(x.Selector, y.Selector)
	}
	sameSpread := func(x, y Spread) bool {
		return x.TopologyKey == y.TopologyKey && x.MaxSkew == y.MaxSkew &&
			x.MinDomains == y.MinDomains && maps.Equal(x.Selector, y.Selector)
	}
	return a.CPU == b.CPU && a.Memory == b.Memory &&
		maps.Equal(a.Labels, b.Labels) &&
		maps.Equal(a.NodeSelector, b.NodeSelector) &&
		slices.Equal(a.Tolerations, b.Tolerations) &&
		slices.EqualFunc(a.Affinity, b.Affinity, sameTerm) &&
		slices.EqualFunc(a.AntiAffinity, b.AntiAffinity, sameTerm) &&
		slices.EqualFunc(a.Spread, b.Spread, sameSpread)
}
