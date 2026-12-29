package berth

import "slices"

// reasons is a set of grounds for which nodes were rejected for a pod. The
// queue uses it to decide which changes are worth another look at the pod.
type reasons uint8

const (
	rejectedNode         reasons = 1 << iota // cordon, taint or node selector
	rejectedResources                        // not enough CPU or memory left
	rejectedAffinity                         // an affinity term does not hold
	rejectedAntiAffinity                     // an anti-affinity term, of either side
	rejectedSpread                           // a spread constraint does not hold
)

// constraints is what the pods in the index demand of the node of one pod. It
// is worked out once and then applied to every node.
type constraints struct {
	required []requirement
	banned   map[label]bool // domains closed to the pod by anti-affinity
	spread   []skewLimit
}

// skewLimit is what one spread constraint asks of a node.
type skewLimit struct {
	Spread
	counts map[string]int // per domain: matching pods on eligible nodes
	self   int            // 1 if the pod is counted itself
}

// requirement is what one affinity term asks of a node.
type requirement struct {
	key      string
	anywhere bool            // any domain of the key will do
	values   map[string]bool // otherwise, the domains that will
}

func (c *Cluster) constraintsFor(p *pod) constraints {
	cons := constraints{banned: make(map[label]bool)}
	ban := func(node, key string) {
		if value, ok := c.nodes[node].Labels[key]; ok {
			cons.banned[label{key, value}] = true
		}
	}

	for _, term := range p.spec.Affinity {
		hosts := c.index.hosts(term.Selector, false)
		r := requirement{key: term.TopologyKey, values: make(map[string]bool)}
		if len(hosts) == 0 {
			// The first pod of a group would otherwise wait for itself.
			r.anywhere = matches(term.Selector, p.spec.Labels)
		}
		for _, host := range hosts {
			if value, ok := c.nodes[host].Labels[term.TopologyKey]; ok {
				r.values[value] = true
			}
		}
		cons.required = append(cons.required, r)
	}

	for _, term := range p.spec.AntiAffinity {
		for _, host := range c.index.hosts(term.Selector, true) {
			ban(host, term.TopologyKey)
		}
	}

	for _, s := range p.spec.Spread {
		limit := skewLimit{Spread: s, counts: make(map[string]int)}
		if matches(s.Selector, p.spec.Labels) {
			limit.self = 1
		}
		pods := c.index.count(s.Selector)
		for name, n := range c.nodes {
			if value, ok := eligible(n, p, s.TopologyKey); ok {
				limit.counts[value] += pods[name]
			}
		}
		cons.spread = append(cons.spread, limit)
	}

	// Anti-affinity is symmetric: the pods that are there may object to p.
	for other, node := range c.index.guards {
		for _, term := range other.spec.AntiAffinity {
			if matches(term.Selector, p.spec.Labels) {
				ban(node, term.TopologyKey)
			}
		}
	}
	return cons
}

// check returns why p cannot run on n, or 0 if it can. Only the first ground
// found is reported: the node stays closed as long as that one holds.
func (c *Cluster) check(p *pod, n *Node, cons constraints) reasons {
	if !admits(n, p) {
		return rejectedNode
	}
	// Written as a subtraction so that large requests cannot overflow. A node
	// that is overcommitted after an update admits nothing, not even a pod
	// without requests.
	used := c.index.used[n.Name]
	if p.spec.CPU > n.CPU-used.cpu || p.spec.Memory > n.Memory-used.memory {
		return rejectedResources
	}
	for _, r := range cons.required {
		value, ok := n.Labels[r.key]
		if !ok || !r.anywhere && !r.values[value] {
			return rejectedAffinity
		}
	}
	for k, v := range n.Labels {
		if cons.banned[label{k, v}] {
			return rejectedAntiAffinity
		}
	}
	for _, limit := range cons.spread {
		value, ok := eligible(n, p, limit.TopologyKey)
		if !ok || !limit.allows(value) {
			return rejectedSpread
		}
	}
	return 0
}

// eligible returns the domain of the node for a spread constraint of p with the
// key, if the node is eligible. Taints and cordons play no part.
func eligible(n *Node, p *pod, key string) (string, bool) {
	value, ok := n.Labels[key]
	return value, ok && matches(p.spec.NodeSelector, n.Labels)
}

// allows judges the constraint with the pod in the domain.
func (l skewLimit) allows(domain string) bool {
	count := l.counts[domain] + l.self
	lowest := count
	for value, n := range l.counts {
		if value != domain {
			lowest = min(lowest, n)
		}
	}
	if len(l.counts) < l.MinDomains {
		lowest = 0
	}
	return count-lowest <= l.MaxSkew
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

// fitting returns those of the nodes on which p can run, in the order given. It
// adds the grounds for leaving out the others to why.
func (c *Cluster) fitting(p *pod, nodes []*Node, why *reasons) []*Node {
	cons := c.constraintsFor(p)
	var fit []*Node
	for _, n := range nodes {
		if r := c.check(p, n, cons); r != 0 {
			*why |= r
		} else {
			fit = append(fit, n)
		}
	}
	return fit
}
