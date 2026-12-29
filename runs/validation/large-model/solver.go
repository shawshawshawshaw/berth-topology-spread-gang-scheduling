// The large-scale model. It is the literal model of hidden/model_test.go with one
// replacement: for gangs of alike members (the third tier of section 7) the
// exhaustive choice over members is replaced by counting.
//
// Method: a dynamic programme over the spread domains that evaluates the
// definition of section 5 directly. A state remembers how many members have been
// handed out, the lowest count among the domains seen so far and the highest
// count among the domains that received a member (one pair per judged world and
// constraint). With two nested constraints the inner domains of one outer domain
// are combined first. No minimum level is guessed and no intervals are
// intersected; the only shortcut drops counts above "what the smallest domain
// can ever hold, plus MaxSkew".
package berth

import (
	"math"
	"os"
	"reflect"
	"slices"
)

// chooser selects the implementation of choose; the naive ones only serve to
// show how hard a size case is.
var chooser = os.Getenv("CHOOSER")

func (m *Cluster) choose(members []*hvPod, need int, world []hvOn, ahead []hvPlace, anyOne bool) ([]hvPlace, bool) {
	switch {
	case chooser == "exhaustive" || !m.countable(members):
		return m.chooseExhaustive(members, need, world, ahead, anyOne)
	case chooser == "naive1":
		return m.chooseNaive(members, need, world, ahead, anyOne, false)
	case chooser == "naive2":
		return m.chooseNaive(members, need, world, ahead, anyOne, true)
	}
	return m.chooseCount(members, need, world, ahead, anyOne)
}

// countable: alike, no affinity, no anti-affinity among the members, at most two
// spread constraints and then nested ones.
func (m *Cluster) countable(members []*hvPod) bool {
	first := members[0].spec
	if len(first.Affinity) > 0 || len(first.Spread) > 2 {
		return false
	}
	for _, t := range first.AntiAffinity {
		if hvMatches(t.Selector, first.Labels) {
			return false
		}
	}
	if len(first.Spread) == 2 {
		a, b := first.Spread[0].TopologyKey, first.Spread[1].TopologyKey
		if !m.within(a, b) && !m.within(b, a) {
			return false
		}
	}
	first.Name = ""
	for _, p := range members[1:] {
		other := p.spec
		other.Name = ""
		if !reflect.DeepEqual(first, other) {
			return false
		}
	}
	return true
}

// within: each domain of the inner key lies within a domain of the outer key.
func (m *Cluster) within(inner, outer string) bool {
	in := map[string]string{}
	for _, n := range m.nodes {
		v, ok := n.Labels[inner]
		if !ok {
			continue
		}
		o, ok := n.Labels[outer]
		if before, seen := in[v]; !ok || (seen && before != o) {
			return false
		}
		in[v] = o
	}
	return true
}

// limit is a spread constraint that counts the members themselves.
type limit struct {
	skew   int
	forced bool    // fewer domains than MinDomains
	domain []int   // domain of each node, in rank order (-1: not eligible)
	base   [][]int // per world and domain: matching pods that are there already
	top    []int   // per world: a count no minimum can ever exceed
}

type counting struct {
	rank   []string
	room   []int    // how many members each node takes at most, in rank order
	limits []*limit // none, one, or two with the outer one first
	parent []int    // with two: the outer domain of each inner domain
}

func fits(free, request int) int {
	switch {
	case free < 0:
		return 0
	case request == 0:
		return math.MaxInt32
	}
	return free / request
}

func (m *Cluster) prepare(members []*hvPod, world []hvOn, ahead []hvPlace) *counting {
	t := members[0].spec
	c := &counting{rank: m.ranks(world)}
	worlds := [][]hvOn{world}
	if len(ahead) > 0 {
		nominated := slices.Clone(world)
		for _, pl := range ahead {
			nominated = append(nominated, hvOn{pod: pl.pod, node: pl.node})
		}
		worlds = append(worlds, nominated)
	}
	c.room = make([]int, len(c.rank))
	for j, name := range c.rank {
		i, _ := m.node(name)
		n := m.nodes[i]
		if !hvNodeAdmits(n, t) {
			continue
		}
		room := len(members)
		for _, w := range worlds {
			cpu, mem := hvUsed(w, name)
			room = min(room, fits(n.CPU-cpu, t.CPU), fits(n.Memory-mem, t.Memory))
			state := append(slices.Clone(w), hvOn{pod: members[0], node: name})
			if !m.antiHolds(state, len(w)) {
				room = 0
			}
			// A constraint that does not count the members is judged node by node.
			for _, s := range t.Spread {
				if hvMatches(s.Selector, t.Labels) {
					continue
				}
				alone := t
				alone.Spread = []Spread{s}
				state[len(w)].pod = &hvPod{spec: alone}
				if !m.spreadHolds(state, len(w)) {
					room = 0
				}
			}
		}
		c.room[j] = room
	}
	var counted []Spread
	for _, s := range t.Spread {
		if hvMatches(s.Selector, t.Labels) {
			counted = append(counted, s)
		}
	}
	// The outer constraint goes first.
	if len(counted) == 2 && !m.within(counted[1].TopologyKey, counted[0].TopologyKey) {
		counted[0], counted[1] = counted[1], counted[0]
	}
	for _, s := range counted {
		ids := map[string]int{}
		eligible := func(name string) (int, bool) {
			i, ok := m.node(name)
			if !ok || !hvMatches(t.NodeSelector, m.nodes[i].Labels) {
				return 0, false
			}
			v, ok := m.nodes[i].Labels[s.TopologyKey]
			if !ok {
				return 0, false
			}
			if _, seen := ids[v]; !seen {
				ids[v] = len(ids)
			}
			return ids[v], true
		}
		for _, n := range m.nodes {
			eligible(n.Name)
		}
		l := &limit{skew: s.MaxSkew, forced: len(ids) < s.MinDomains, domain: make([]int, len(c.rank))}
		for j, name := range c.rank {
			d, ok := eligible(name)
			if !ok {
				d, c.room[j] = -1, 0
			}
			l.domain[j] = d
		}
		for _, w := range worlds {
			base := make([]int, len(ids))
			for _, o := range w {
				if d, ok := eligible(o.node); ok && !o.terminating && hvMatches(s.Selector, o.pod.spec.Labels) {
					base[d]++
				}
			}
			l.base = append(l.base, base)
		}
		c.limits = append(c.limits, l)
	}
	for _, l := range c.limits {
		capacity := make([]int, len(l.base[0]))
		for j, r := range c.room {
			if r > 0 {
				capacity[l.domain[j]] += r
			}
		}
		for _, base := range l.base {
			top := math.MaxInt32
			for d := range base {
				top = min(top, base[d]+capacity[d])
			}
			if l.forced {
				top = 0
			}
			l.top = append(l.top, top)
		}
	}
	if len(c.limits) == 2 {
		outer, inner := c.limits[0], c.limits[1]
		c.parent = make([]int, len(inner.base[0]))
		for _, n := range m.nodes {
			for j, name := range c.rank {
				if name == n.Name && inner.domain[j] >= 0 {
					c.parent[inner.domain[j]] = outer.domain[j]
				}
			}
		}
	}
	return c
}

// leaf is the innermost limit: its domains are what members are handed out to.
func (c *counting) leaf() *limit {
	if len(c.limits) == 0 {
		return nil
	}
	return c.limits[len(c.limits)-1]
}

const none = math.MaxInt32

// seen summarises the domains handled so far, per world: the highest count of a
// domain with members and the lowest count of any domain.
type seen struct{ high0, high1, low0, low1 int }

func nothing() seen { return seen{0, 0, none, none} }

func (s seen) with(t seen) seen {
	return seen{max(s.high0, t.high0), max(s.high1, t.high1), min(s.low0, t.low0), min(s.low1, t.low1)}
}

// one is the summary of domain d holding y members.
func (l *limit) one(d, y int) seen {
	s := seen{0, 0, l.base[0][d] + y, none}
	if y > 0 {
		s.high0 = s.low0
	}
	if len(l.base) > 1 {
		s.low1 = l.base[1][d] + y
		if y > 0 {
			s.high1 = s.low1
		}
	}
	return s
}

// possible: the lowest count only falls and the highest only rises, so a domain
// that is too high now stays too high.
func (l *limit) possible(s seen) bool {
	check := func(high, low, top int) bool {
		low = min(low, top)
		if l.forced {
			low = 0
		}
		return high-low <= l.skew
	}
	if !check(s.high0, s.low0, l.top[0]) {
		return false
	}
	return len(l.base) < 2 || check(s.high1, s.low1, l.top[1])
}

type key struct{ total, high0, high1, innerHigh0, innerHigh1 int }

type lows struct{ low0, low1, innerLow0, innerLow1 int }

type table map[key][]lows

// add keeps, for a key, the minima that no others are at least as high as.
func (t table) add(k key, l lows) {
	front := t[k]
	above := func(a, b lows) bool {
		return a.low0 >= b.low0 && a.low1 >= b.low1 && a.innerLow0 >= b.innerLow0 && a.innerLow1 >= b.innerLow1
	}
	for _, f := range front {
		if above(f, l) {
			return
		}
	}
	front = slices.DeleteFunc(front, func(f lows) bool { return above(l, f) })
	t[k] = append(front, l)
}

// spreadOver hands members out to the listed domains of l, domain d taking
// between least[d] and most[d], at most want in all. The result is keyed by
// total and highest counts of l.
func (l *limit) spreadOver(domains []int, want int, least, most []int) table {
	states := table{{}: {{none, none, none, none}}}
	for _, d := range domains {
		next := table{}
		for k, fronts := range states {
			for y := least[d]; y <= most[d] && k.total+y <= want; y++ {
				add := l.one(d, y)
				for _, f := range fronts {
					s := seen{k.high0, k.high1, f.low0, f.low1}.with(add)
					if l.possible(s) {
						next.add(key{total: k.total + y, high0: s.high0, high1: s.high1}, lows{s.low0, s.low1, none, none})
					}
				}
			}
		}
		states = next
	}
	return states
}

// feasible reports whether exactly want members can be handed out, leaf domain d
// taking between least[d] and most[d] of them.
func (c *counting) feasible(want int, least, most []int) bool {
	if len(c.limits) == 1 {
		l := c.limits[0]
		all := make([]int, len(least))
		for d := range all {
			all[d] = d
		}
		for k := range l.spreadOver(all, want, least, most) {
			if k.total == want {
				return true
			}
		}
		return false
	}
	outer, inner := c.limits[0], c.limits[1]
	children := make([][]int, len(outer.base[0]))
	for d, p := range c.parent {
		children[p] = append(children[p], d)
	}
	states := table{{}: {{none, none, none, none}}}
	for o := range children {
		below := inner.spreadOver(children[o], want, least, most)
		next := table{}
		for k, fronts := range states {
			for in, insides := range below {
				if k.total+in.total > want {
					continue
				}
				add := outer.one(o, in.total)
				for _, f := range fronts {
					s := seen{k.high0, k.high1, f.low0, f.low1}.with(add)
					if !outer.possible(s) {
						continue
					}
					for _, inside := range insides {
						i := seen{k.innerHigh0, k.innerHigh1, f.innerLow0, f.innerLow1}.with(
							seen{in.high0, in.high1, inside.low0, inside.low1})
						if inner.possible(i) {
							next.add(key{k.total + in.total, s.high0, s.high1, i.high0, i.high1},
								lows{s.low0, s.low1, i.low0, i.low1})
						}
					}
				}
			}
		}
		states = next
	}
	for k := range states {
		if k.total == want {
			return true
		}
	}
	return false
}

// atMost is how many members more the domain of node j can take under l.
func (l *limit) atMost(j, already int) int {
	d, most := l.domain[j], math.MaxInt32
	for w, base := range l.base {
		most = min(most, max(0, l.top[w]+l.skew-base[d]-already))
	}
	return most
}

func (m *Cluster) chooseCount(members []*hvPod, need int, world []hvOn, ahead []hvPlace, anyOne bool) ([]hvPlace, bool) {
	c := m.prepare(members, world, ahead)
	total := 0
	for _, r := range c.room {
		total += r
	}
	leaf := c.leaf()
	var least, most []int // per leaf domain: handed out already, and still free
	if leaf != nil {
		least, most = make([]int, len(leaf.base[0])), make([]int, len(leaf.base[0]))
		for j, r := range c.room {
			if r > 0 {
				most[leaf.domain[j]] += r
			}
		}
	}
	high := func() []int {
		h := make([]int, len(least))
		for d := range h {
			h[d] = least[d] + most[d]
		}
		return h
	}
	best := -1
	for k := min(len(members), total); k >= need && best < 0; k-- {
		if leaf == nil || c.feasible(k, least, high()) {
			best = k
		}
	}
	if best < 0 {
		return nil, false
	}
	if anyOne {
		return nil, true
	}
	// Most on the best-ranked node, then most on the next, and so on.
	var places []hvPlace
	used := make([][]int, len(c.limits)) // per limit and domain: handed out
	for i, l := range c.limits {
		used[i] = make([]int, len(l.base[0]))
	}
	for j, name := range c.rank {
		take := min(c.room[j], best-len(places))
		if leaf != nil && c.room[j] > 0 {
			d := leaf.domain[j]
			most[d] -= c.room[j]
			for i, l := range c.limits {
				take = min(take, l.atMost(j, used[i][l.domain[j]]))
			}
			for ; take >= 0; take-- {
				least[d] += take
				if c.feasible(best, least, high()) {
					break
				}
				least[d] -= take
			}
			for i, l := range c.limits {
				used[i][l.domain[j]] += max(take, 0)
			}
		}
		for range max(take, 0) {
			places = append(places, hvPlace{members[len(places)], name})
		}
	}
	if len(places) != best {
		panic("count: the placement does not have the size that was found")
	}
	return places, true
}

// chooseNaive is what a search over "how many per node" with symmetry breaking
// does: most members first, most on the best node first, spread checked at the
// end. With bounded, it also prunes a domain that would be more than MaxSkew
// above the highest value the minimum can ever reach.
func (m *Cluster) chooseNaive(members []*hvPod, need int, world []hvOn, ahead []hvPlace, anyOne, bounded bool) ([]hvPlace, bool) {
	c := m.prepare(members, world, ahead)
	rest := make([]int, len(c.rank)+1)
	for j := len(c.rank) - 1; j >= 0; j-- {
		rest[j] = rest[j+1] + c.room[j]
	}
	x := make([]int, len(c.rank))
	in := make([][]int, len(c.limits))
	for i, l := range c.limits {
		in[i] = make([]int, len(l.base[0]))
	}
	valid := func() bool {
		for i, l := range c.limits {
			for _, base := range l.base {
				low := math.MaxInt32
				for d := range base {
					low = min(low, base[d]+in[i][d])
				}
				if l.forced {
					low = 0
				}
				for d := range base {
					if in[i][d] > 0 && base[d]+in[i][d]-low > l.skew {
						return false
					}
				}
			}
		}
		return true
	}
	var walk func(j, left int) bool
	walk = func(j, left int) bool {
		if left == 0 {
			return valid()
		}
		if j == len(c.rank) || rest[j] < left {
			return false
		}
		top := min(c.room[j], left)
		if bounded && c.room[j] > 0 {
			for i, l := range c.limits {
				top = min(top, l.atMost(j, in[i][l.domain[j]]))
			}
		}
		for v := max(top, 0); v >= 0; v-- {
			x[j] = v
			for i, l := range c.limits {
				if v > 0 {
					in[i][l.domain[j]] += v
				}
			}
			ok := walk(j+1, left-v)
			for i, l := range c.limits {
				if v > 0 {
					in[i][l.domain[j]] -= v
				}
			}
			if ok {
				return true
			}
			x[j] = 0
		}
		return false
	}
	for k := min(len(members), rest[0]); k >= need; k-- {
		if walk(0, k) {
			var places []hvPlace
			for j, name := range c.rank {
				for range x[j] {
					places = append(places, hvPlace{members[len(places)], name})
				}
			}
			return places, true
		}
	}
	return nil, false
}
