package berth

import "slices"

// This file holds the rules of section 3 of the contract, prepared so that a
// search can apply them to many placements cheaply: nodes and pending members
// are referred to by position, and domains by number.

// reasons is a set of grounds for which placements were rejected for a unit.
// The queue uses it to decide which changes are worth another look at the unit.
type reasons uint8

const (
	rejectedNode         reasons = 1 << iota // cordon, taint or node selector
	rejectedResources                        // not enough CPU or memory left
	rejectedAffinity                         // an affinity term does not hold
	rejectedAntiAffinity                     // an anti-affinity term, of either side
	rejectedSpread                           // a spread constraint does not hold
)

// unplaced stands for a member that the placement leaves pending.
const unplaced = -1

// banned returns the domains that the pods in the index close to p, by its own
// anti-affinity or by theirs.
func (c *Cluster) banned(p *pod) map[label]bool {
	banned := make(map[label]bool)
	ban := func(node, key string) {
		if value, ok := c.nodes[node].Labels[key]; ok {
			banned[label{key, value}] = true
		}
	}
	for _, term := range p.spec.AntiAffinity {
		for host := range c.index.hosts(term.Selector, true) {
			ban(host, term.TopologyKey)
		}
	}
	for other, node := range c.index.guards {
		for _, term := range other.spec.AntiAffinity {
			if matches(term.Selector, p.spec.Labels) {
				ban(node, term.TopologyKey)
			}
		}
	}
	return banned
}

// admits reports whether the properties of the node itself allow the pod.
func admits(n *Node, p *pod) bool {
	if n.Cordoned || !matches(p.spec.NodeSelector, n.Labels) {
		return false
	}
	for _, taint := range n.Taints {
		if !slices.Contains(p.spec.Tolerations, taint) {
			return false
		}
	}
	return true
}

// closed reports whether the node is in one of the banned domains.
func closed(n *Node, banned map[label]bool) bool {
	for k, v := range n.Labels {
		if banned[label{k, v}] {
			return true
		}
	}
	return false
}

// spreadDomains is domains for a spread constraint of p, which knows only the
// eligible nodes.
func spreadDomains(nodes []*Node, p *pod, constraint Spread) ([]int, int) {
	return domains(nodes, constraint.TopologyKey, func(n *Node) bool {
		return matches(p.spec.NodeSelector, n.Labels)
	})
}

// domainCounts returns for each domain the number of pods on its nodes that the
// selector matches and that count for spread. domain numbers the nodes.
func (c *Cluster) domainCounts(nodes []*Node, domain []int, key string, size int, selector map[string]string) []int {
	numbers := make(map[string]int)
	for i, n := range nodes {
		if d := domain[i]; d >= 0 {
			numbers[n.Labels[key]] = d
		}
	}
	count := make([]int, size)
	for host, pods := range c.index.hosts(selector, false) {
		if value, ok := c.nodes[host].Labels[key]; ok {
			if d, ok := numbers[value]; ok {
				count[d] += pods
			}
		}
	}
	return count
}

// domains numbers the domains of the key among the nodes that are included. It
// returns the number of the domain of each node, or -1, and how many there are.
func domains(nodes []*Node, key string, include func(*Node) bool) ([]int, int) {
	numbers := make(map[string]int)
	of := make([]int, len(nodes))
	for i, n := range nodes {
		value, ok := n.Labels[key]
		if !ok || include != nil && !include(n) {
			of[i] = -1
			continue
		}
		if _, seen := numbers[value]; !seen {
			numbers[value] = len(numbers)
		}
		of[i] = numbers[value]
	}
	return of, len(numbers)
}

// affinityRule is one affinity term of one member.
type affinityRule struct {
	member   int
	domain   []int  // per node
	occupied []bool // per domain: a matching pod of the cluster is there
	exists   bool   // there is a matching pod of the cluster anywhere
	self     bool   // the term matches the member itself
	peers    []int  // the other members the term matches
}

// holds judges the rule for a placement, given as the node of each member.
func (r *affinityRule) holds(at []int) bool {
	node := at[r.member]
	if node == unplaced {
		return true
	}
	domain := r.domain[node]
	if domain < 0 {
		return false
	}
	if r.occupied[domain] {
		return true
	}
	alone := !r.exists
	for _, peer := range r.peers {
		if at[peer] == unplaced {
			continue
		}
		if r.domain[at[peer]] == domain {
			return true
		}
		alone = false
	}
	// The first of a group would otherwise wait for itself.
	return alone && r.self
}

// spreadRule is one spread constraint of one member.
type spreadRule struct {
	member     int
	domain     []int // per node; -1 on nodes that are not eligible
	count      []int // per domain: matching pods of the cluster
	total      []int // scratch space for count plus the placement
	maxSkew    int
	minDomains int
	peers      []int // the members the selector matches, possibly the member itself
}

func (r *spreadRule) holds(at []int) bool {
	node := at[r.member]
	if node == unplaced {
		return true
	}
	domain := r.domain[node]
	if domain < 0 {
		return false
	}
	copy(r.total, r.count)
	for _, peer := range r.peers {
		if at[peer] != unplaced && r.domain[at[peer]] >= 0 {
			r.total[r.domain[at[peer]]]++
		}
	}
	lowest := 0
	if len(r.total) >= r.minDomains {
		lowest = slices.Min(r.total)
	}
	return r.total[domain]-lowest <= r.maxSkew
}

// peers returns the positions of the pods the selector matches.
func peers(pods []*pod, selector map[string]string) []int {
	var found []int
	for i, p := range pods {
		if matches(selector, p.spec.Labels) {
			found = append(found, i)
		}
	}
	return found
}

// observe adds to the search the affinity and spread rules of its members, as
// they stand with the pods that are now in the index.
func (c *Cluster) observe(s *search) {
	position := make(map[string]int, len(s.nodes))
	for i, n := range s.nodes {
		position[n.Name] = i
	}
	for i, p := range s.pods {
		for _, term := range p.spec.Affinity {
			r := affinityRule{
				member: i,
				self:   matches(term.Selector, p.spec.Labels),
				peers:  slices.DeleteFunc(peers(s.pods, term.Selector), func(j int) bool { return j == i }),
			}
			var n int
			r.domain, n = domains(s.nodes, term.TopologyKey, nil)
			r.occupied = make([]bool, n)
			hosts := c.index.hosts(term.Selector, false)
			r.exists = len(hosts) > 0
			for host := range hosts {
				if d := r.domain[position[host]]; d >= 0 {
					r.occupied[d] = true
				}
			}
			s.affinity = append(s.affinity, r)
		}
		for _, constraint := range p.spec.Spread {
			r := spreadRule{
				member:     i,
				maxSkew:    constraint.MaxSkew,
				minDomains: constraint.MinDomains,
				peers:      peers(s.pods, constraint.Selector),
			}
			var n int
			r.domain, n = spreadDomains(s.nodes, p, constraint)
			r.count, r.total = c.domainCounts(s.nodes, r.domain, constraint.TopologyKey, n, constraint.Selector), make([]int, n)
			s.spread = append(s.spread, r)
		}
	}
}
