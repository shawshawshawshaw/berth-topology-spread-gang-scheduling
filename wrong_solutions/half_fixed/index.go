package berth

// The index summarises the pods that are on a node, running or terminating, so
// that judging a node does not require a look at every pod of the cluster. It
// is updated on every transition.
//
// Entries can also be added and taken out again for a moment, to judge the
// cluster as it would be with some pods more or less.
type index struct {
	used   map[string]resources        // node -> what its pods request
	pods   map[string]map[*pod]bool    // node -> pod -> whether it is terminating
	labels map[label]map[string]*tally // label -> node -> pods carrying it
	guards map[*pod]string             // pods with anti-affinity terms -> node
}

type resources struct {
	cpu, memory int
}

// label is one key=value pair. It names a label of a pod and, for the labels of
// nodes, a topology domain.
type label struct {
	key, value string
}

// tally counts pods by phase, because affinity only sees running pods while
// anti-affinity sees terminating ones as well.
type tally struct {
	running, terminating int
}

func newIndex() index {
	return index{
		used:   make(map[string]resources),
		pods:   make(map[string]map[*pod]bool),
		labels: make(map[label]map[string]*tally),
		guards: make(map[*pod]string),
	}
}

// add enters p as a pod on the node.
func (x *index) add(p *pod, node string, terminating bool) {
	used := x.used[node]
	used.cpu += p.spec.CPU
	used.memory += p.spec.Memory
	x.used[node] = used

	if x.pods[node] == nil {
		x.pods[node] = make(map[*pod]bool)
	}
	x.pods[node][p] = terminating

	for k, v := range p.spec.Labels {
		l := label{k, v}
		if x.labels[l] == nil {
			x.labels[l] = make(map[string]*tally)
		}
		t := x.labels[l][node]
		if t == nil {
			t = &tally{}
			x.labels[l][node] = t
		}
		t.count(terminating, 1)
	}

	if len(p.spec.AntiAffinity) > 0 {
		x.guards[p] = node
	}
}

// remove takes out the pod that was added on the node.
func (x *index) remove(p *pod, node string) {
	terminating := x.pods[node][p]

	used := x.used[node]
	used.cpu -= p.spec.CPU
	used.memory -= p.spec.Memory
	x.used[node] = used

	delete(x.pods[node], p)
	if len(x.pods[node]) == 0 {
		delete(x.pods, node)
	}

	for k, v := range p.spec.Labels {
		l := label{k, v}
		t := x.labels[l][node]
		t.count(terminating, -1)
		if *t == (tally{}) {
			delete(x.labels[l], node)
		}
		if len(x.labels[l]) == 0 {
			delete(x.labels, l)
		}
	}

	delete(x.guards, p)
}

func (t *tally) count(terminating bool, delta int) {
	if terminating {
		t.terminating += delta
	} else {
		t.running += delta
	}
}

// hosts returns, in no particular order, the nodes that have a pod matched by
// the selector. Terminating pods are considered only if asked for.
func (x *index) hosts(selector map[string]string, terminating bool) []string {
	var hosts []string

	// The tallies answer a selector with a single pair directly.
	if len(selector) == 1 {
		for k, v := range selector {
			for node, t := range x.labels[label{k, v}] {
				if t.running > 0 || terminating && t.terminating > 0 {
					hosts = append(hosts, node)
				}
			}
		}
		return hosts
	}

	// Otherwise the pods have to be looked at one by one.
	for node, pods := range x.pods {
		for p, ending := range pods {
			if (terminating || !ending) && matches(selector, p.spec.Labels) {
				hosts = append(hosts, node)
				break
			}
		}
	}
	return hosts
}

// count returns, for each node, the number of running pods matched by the
// selector.
func (x *index) count(selector map[string]string) map[string]int {
	counts := make(map[string]int)
	if len(selector) == 1 {
		for k, v := range selector {
			for node, t := range x.labels[label{k, v}] {
				counts[node] = t.running
			}
		}
		return counts
	}
	for node, pods := range x.pods {
		for p, ending := range pods {
			if !ending && matches(selector, p.spec.Labels) {
				counts[node]++
			}
		}
	}
	return counts
}

// matches reports whether the labels contain all pairs of the selector.
func matches(selector, labels map[string]string) bool {
	for k, want := range selector {
		if got, ok := labels[k]; !ok || got != want {
			return false
		}
	}
	return true
}
