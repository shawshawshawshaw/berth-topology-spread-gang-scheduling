package berth

import "slices"

// Members that are alike, keep no member away from another and ask for no
// affinity differ from one placement to the next only in how many of them each
// node takes. With at most two spread constraints, one within the other, that
// is worked out directly, so gangs far larger than the search can handle are
// placed. The result is exactly that of the search:
//
// Swapping two alike members changes neither validity nor the number placed, so
// in the preferred placement the node ranks never decrease in order of creation.
// It therefore has as many members as possible, among those placements as many
// as possible on the best node, then on the second, and so on.
//
// Each node has room for some number of members (node, resources and the
// anti-affinity of pods that are there). What remains are the constraints that
// select the members, which only care how many each domain takes. Suppose the
// pods of the cluster count b per domain and the placement adds y. The domains
// that take members may have at most MaxSkew more than the lowest b+y. That
// holds if and only if there is a level L with b+y >= L everywhere and
// b+y <= L+MaxSkew wherever y > 0: the lowest count itself is such a level. So
// for given levels, one for each constraint and, with pods nominated ahead, one
// for each way of counting, every domain has a range for y on its own.
//
// With the domains of one constraint within those of the other, these ranges
// are nested, and sums of ranges of integers are ranges again. So for given
// levels it is easy to say whether some number of members fits, and to fill the
// nodes in order of rank. The levels are searched by halving a box of them:
// ranges as wide as anywhere in the box give a result at least as good as any
// level in it can, which rules out whole boxes.

// layer is one constraint that selects the members, or none at all.
type layer struct {
	domain     []int   // per node: its domain, or -1
	size       int     // number of domains
	counts     [][]int // per judgement: the pods of the cluster in each domain
	skew       int
	minDomains int
}

// level identifies one of the levels to be chosen.
type level struct {
	layer int
	count []int
}

// filling is the choice of how many members each node takes.
type filling struct {
	need, k int
	room    []int    // per node
	cell    []int    // per node: its domain in the inner layer
	outer   []int    // per inner domain: the outer domain around it
	cap     [2][]int // per layer and domain: the room on its nodes
	skew    [2]int
	domains [2]int // MinDomains
	levels  []level

	// Scratch space of fill: the ranges under the box at hand, per layer (0
	// inner, 1 outer) and domain, the sums of the inner ranges per outer domain,
	// and the members taken by each inner domain.
	low, high          [2][]int
	least, most, taken []int
}

// interchangeable reports whether the pods are covered by findAlike.
func interchangeable(nodes []*Node, pods []*pod) bool {
	first := pods[0].spec
	if len(first.Affinity) > 0 || len(first.Spread) > 2 || len(repelling(first, first)) > 0 {
		return false
	}
	if slices.ContainsFunc(pods[1:], func(p *pod) bool { return !alike(first, p.spec) }) {
		return false
	}
	if len(first.Spread) < 2 || !matches(first.Spread[0].Selector, first.Labels) || !matches(first.Spread[1].Selector, first.Labels) {
		return true
	}
	// Two constraints that select the members have to be nested. Only nodes a
	// member can be on matter, which have both keys.
	a, _ := spreadDomains(nodes, pods[0], first.Spread[0])
	b, _ := spreadDomains(nodes, pods[0], first.Spread[1])
	return within(a, b) || within(b, a)
}

// within reports whether every domain of inner lies in one domain of outer.
func within(inner, outer []int) bool {
	around := make(map[int]int)
	for i, d := range inner {
		if d < 0 || outer[i] < 0 {
			continue
		}
		if o, ok := around[d]; ok && o != outer[i] {
			return false
		}
		around[d] = outer[i]
	}
	return true
}

// findAlike is find for interchangeable pods, with the nodes in order of rank.
// With anyOne it only decides whether there is a placement and returns an empty
// one if so.
//
// A unit for which there is none stays so while no node gets more room and, with
// a spread constraint, the counts and domains stay as they are. why gets the
// ground that limits each node short of room for all members, and spread.
func (c *Cluster) findAlike(nodes []*Node, pods []*pod, need int, ahead []*pod, first bool, why *reasons) []assignment {
	p, k := pods[0], len(pods)
	layers := make([]layer, len(p.spec.Spread))
	count := func() {
		for i, constraint := range p.spec.Spread {
			l := &layers[i]
			counted := c.domainCounts(nodes, l.domain, l.size, constraint.Selector)
			// The same counts twice would only make for more levels.
			if len(l.counts) == 0 || !slices.Equal(l.counts[0], counted) {
				l.counts = append(l.counts, counted)
			}
		}
	}
	for i, constraint := range p.spec.Spread {
		layers[i] = layer{skew: min(constraint.MaxSkew, 1<<30), minDomains: constraint.MinDomains}
		layers[i].domain, layers[i].size = spreadDomains(nodes, p, constraint)
		*why |= rejectedSpread
	}
	count()
	for _, q := range ahead {
		c.index.add(q, q.nominated, false)
	}
	if len(ahead) > 0 {
		count()
	}
	room := c.room(p, nodes, k, why)
	for _, q := range ahead {
		c.index.remove(q, q.nominated)
	}

	var selecting []layer
	for i, l := range layers {
		selects := matches(p.spec.Spread[i].Selector, p.spec.Labels)
		if selects {
			selecting = append(selecting, l)
		}
		for n, d := range l.domain {
			switch {
			case d < 0:
				room[n] = 0
				*why |= rejectedNode
			case !selects && l.full(d):
				// Members that are not counted leave the counts as they are.
				room[n] = 0
			}
		}
	}

	f := newFilling(need, k, room, selecting)
	low, high := f.bounds()
	var found []int
	if bound := f.fill(low, high); bound != nil {
		f.search(low, high, bound, first, &found)
	}
	if found == nil {
		return nil
	}
	placed := []assignment{}
	if !first {
		for i, n := range found[1:] {
			for range n {
				placed = append(placed, assignment{pods[len(placed)], nodes[i].Name})
			}
		}
	}
	return placed
}

// lowest is the minimum of section 5 for the counts.
func (l *layer) lowest(count []int) int {
	occupied := slices.DeleteFunc(slices.Clone(count), func(n int) bool { return n == 0 })
	if len(occupied) == 0 || len(count) < l.minDomains {
		return 0
	}
	return slices.Min(occupied)
}

// full reports whether the domain is beyond the skew as things are.
func (l *layer) full(domain int) bool {
	return slices.ContainsFunc(l.counts, func(count []int) bool {
		return count[domain]-l.lowest(count) > l.skew
	})
}

// newFilling nests the layers. Without any, all nodes make one domain that
// limits nothing. A single layer serves as both, its counts taken only once.
func newFilling(need, k int, room []int, selecting []layer) *filling {
	whole := layer{domain: make([]int, len(room)), size: 1}
	inner, outer := whole, whole
	switch len(selecting) {
	case 1:
		inner, outer = selecting[0], selecting[0]
		inner.counts = nil
	case 2:
		inner, outer = selecting[0], selecting[1]
		if !within(inner.domain, outer.domain) {
			inner, outer = outer, inner
		}
	}

	f := &filling{need: need, k: k, room: room, cell: inner.domain, outer: make([]int, inner.size)}
	for i, l := range []layer{inner, outer} {
		f.cap[i] = make([]int, l.size)
		f.low[i], f.high[i] = make([]int, l.size), make([]int, l.size)
		f.skew[i], f.domains[i] = l.skew, l.minDomains
		for n, d := range l.domain {
			if d >= 0 {
				f.cap[i][d] += room[n]
			}
		}
		for _, count := range l.counts {
			f.levels = append(f.levels, level{i, count})
		}
	}
	f.least, f.most, f.taken = make([]int, outer.size), make([]int, outer.size), make([]int, inner.size)
	for n, r := range room {
		if r > 0 {
			f.outer[inner.domain[n]] = outer.domain[n]
		}
	}
	return f
}

// bounds returns the lowest and highest value worth trying for each level.
func (f *filling) bounds() (low, high []int) {
	low, high = make([]int, len(f.levels)), make([]int, len(f.levels))
	for i, l := range f.levels {
		// With fewer domains than MinDomains the level is 0 whatever happens.
		if len(l.count) == 0 || len(l.count) < f.domains[l.layer] {
			continue
		}
		// A level below the lowest count allows nothing that this one does not.
		// A level costs as many members as it takes to reach it everywhere,
		// and no domain can be raised beyond its room. So there are at most
		// k+1 values, however high the counts are. Nor is it of use to go
		// beyond where every domain may take all it has room for already.
		occupied := slices.DeleteFunc(slices.Clone(l.count), func(n int) bool { return n == 0 })
		if len(occupied) == 0 {
			continue
		}
		low[i] = slices.Min(occupied)
		high[i] = low[i]
		full := 0
		for d, count := range l.count {
			full = max(full, count+min(f.cap[l.layer][d], f.k)-f.skew[l.layer])
		}
		for high[i] < min(low[i]+f.k, full) && f.reachable(l, high[i]+1) {
			high[i]++
		}
	}
	return low, high
}

// reachable reports whether the level can be met at all.
func (f *filling) reachable(l level, value int) bool {
	cost := 0
	for d, count := range l.count {
		if count == 0 {
			continue
		}
		short := max(0, value-count)
		cost += short
		if short > f.cap[l.layer][d] || cost > f.k {
			return false
		}
	}
	return true
}

// search improves best with the results for levels in the box from low to high,
// of which bound is what fill returns. A result is the number of members
// followed by the number on each node, and a greater one is preferred. With
// first any result will do, and the search is over with it.
func (f *filling) search(low, high, bound []int, first bool, best *[]int) bool {
	if slices.Compare(bound, *best) <= 0 {
		return false
	}
	wide := -1
	for i := range low {
		if high[i] > low[i] && (wide < 0 || high[i]-low[i] > high[wide]-low[wide]) {
			wide = i
		}
	}
	if wide < 0 {
		*best = bound
		return first
	}
	// The half with the better bound goes first, as what is found in it may
	// well rule out the other one.
	middle := low[wide] + (high[wide]-low[wide])/2
	type half struct{ low, high, bound []int }
	better := half{low: slices.Clone(low), high: slices.Clone(high)}
	worse := half{low: slices.Clone(low), high: slices.Clone(high)}
	better.low[wide], worse.high[wide] = middle+1, middle
	better.bound, worse.bound = f.fill(better.low, better.high), f.fill(worse.low, worse.high)
	if slices.Compare(worse.bound, better.bound) > 0 {
		better, worse = worse, better
	}
	return f.search(better.low, better.high, better.bound, first, best) ||
		f.search(worse.low, worse.high, worse.bound, first, best)
}

// fill returns the result for the widest ranges that any levels in the box give,
// or nil if the unit needs more members than these allow. For a box of a single
// point the ranges, and so the result, are exact. It first takes out of the box
// levels that cannot be met together with any others in it.
func (f *filling) fill(from, to []int) []int {
	atLeast, count, narrowed := 0, 0, true
	// The result has to be that of the box as it is left, and ranges that have
	// narrowed may narrow it further.
	for narrowed {
		var ok bool
		if atLeast, count, ok = f.ranges(from, to); !ok {
			return nil
		}
		if narrowed, ok = f.narrow(from, to); !ok {
			return nil
		}
	}

	// Fill the nodes in order, each with the most that still leaves room for
	// what the others must at least take.
	result := append(make([]int, 0, len(f.room)+1), count)
	least, taken := f.least, f.taken
	clear(taken)
	for n, room := range f.room {
		if room == 0 {
			result = append(result, 0)
			continue
		}
		inner := f.cell[n]
		outer := f.outer[inner]
		own := max(f.low[0][inner], taken[inner])
		around := max(f.low[1][outer], least[outer])
		limit := min(f.high[1][outer], count-(atLeast-around)) - (least[outer] - own)
		add := min(room, min(f.high[0][inner], limit)-taken[inner])
		taken[inner] += add
		grown := max(f.low[0][inner], taken[inner]) - own
		least[outer] += grown
		atLeast += max(f.low[1][outer], least[outer]) - around
		result = append(result, add)
	}
	return result
}

// ranges works out the range of every domain under the box. It returns the
// least number of members they need and the most they allow of those there are.
func (f *filling) ranges(from, to []int) (atLeast, count int, ok bool) {
	for i := range f.low {
		clear(f.low[i])
		copy(f.high[i], f.cap[i])
	}
	for i, l := range f.levels {
		low, high := f.low[l.layer], f.high[l.layer]
		for d, count := range l.count {
			if count > 0 {
				low[d] = max(low[d], from[i]-count)
			}
			high[d] = min(high[d], max(0, to[i]+f.skew[l.layer]-count))
		}
	}

	// Each outer domain has to be within its own range and the sum of those of
	// the domains in it. least and most are those sums.
	least, most := f.least, f.most
	clear(least)
	clear(most)
	for d, low := range f.low[0] {
		if low > f.high[0][d] {
			return 0, 0, false
		}
		if f.cap[0][d] > 0 {
			least[f.outer[d]] += low
			most[f.outer[d]] += f.high[0][d]
		}
	}
	atMost := 0
	for d, low := range f.low[1] {
		low, high := max(low, least[d]), min(f.high[1][d], most[d])
		if low > high {
			return 0, 0, false
		}
		atLeast += low
		atMost += high
	}
	count = min(f.k, atMost)
	return atLeast, count, count >= f.need && atLeast <= count
}

// narrow raises and lowers the ends of the box: no level can ask a domain for
// more than the highest ranges let it hold, and none can be so low that the
// domain may not hold what the lowest ranges ask of it. It reports whether the
// box became narrower and whether anything is left of it.
func (f *filling) narrow(from, to []int) (narrowed, ok bool) {
	for i, l := range f.levels {
		for d, count := range l.count {
			low, high := f.low[l.layer][d], f.high[l.layer][d]
			if l.layer == 1 {
				low, high = max(low, f.least[d]), min(high, f.most[d])
			}
			if count > 0 && count+high < to[i] {
				to[i], narrowed = count+high, true
			}
			if low > 0 && count+low-f.skew[l.layer] > from[i] {
				from[i], narrowed = count+low-f.skew[l.layer], true
			}
		}
		if from[i] > to[i] {
			return false, false
		}
	}
	return narrowed, true
}

// room returns for each node how many pods like p, at most k, it can take, as
// judged from the pods now in the index.
func (c *Cluster) room(p *pod, nodes []*Node, k int, why *reasons) []int {
	banned := c.banned(p)
	room := make([]int, len(nodes))
	for i, n := range nodes {
		free := resources{c.freeCPU(n), c.freeMemory(n)}
		switch {
		case !admits(n, p):
			*why |= rejectedNode
			continue
		case closed(n, banned):
			*why |= rejectedAntiAffinity
			continue
		case free.cpu < 0 || free.memory < 0:
			// An overcommitted node admits nothing.
		default:
			// Dividing, rather than adding up requests, cannot overflow.
			room[i] = k
			if p.spec.CPU > 0 {
				room[i] = min(room[i], free.cpu/p.spec.CPU)
			}
			if p.spec.Memory > 0 {
				room[i] = min(room[i], free.memory/p.spec.Memory)
			}
		}
		if room[i] < k {
			*why |= rejectedResources
		}
	}
	return room
}
