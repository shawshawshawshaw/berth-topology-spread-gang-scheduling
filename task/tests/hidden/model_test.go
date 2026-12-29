// A naive, literal transcription of docs/CONTRACT.md, used as a reference.
// It has no caches and no wake-up logic: every question is answered by looking
// at the whole state again. Comments name the section of the contract.
package tests

import (
	"maps"
	"slices"
	"sort"
	"strings"

	"berth"
)

// hvSystem is the public interface shared by the cluster under test and the model.
type hvSystem interface {
	AddNode(berth.Node) error
	UpdateNode(berth.Node) error
	RemoveNode(string) error
	CreatePod(berth.Pod) error
	DeletePod(string) error
	CreateGang(berth.Gang) error
	DeleteGang(string) error
	Advance(int) error
	Settle() []berth.Event
	Now() int
	Pod(string) (berth.PodInfo, bool)
	Pods() []berth.PodInfo
	Nodes() []berth.NodeInfo
	Gang(string) (berth.GangInfo, bool)
}

type hvPod struct {
	spec  berth.Pod
	phase berth.Phase
	node  string
	seq   int     // order of creation, shared with gangs
	until int     // when a terminating pod is gone
	gang  *hvGang // the gang it is a member of; a terminating pod is in none
	nom   *hvNomination
}

type hvGang struct {
	spec   berth.Gang
	seq    int
	nom    *hvNomination
	waited bool
}

type hvPlace struct {
	pod  *hvPod
	node string
}

type hvNomination struct {
	places  []hvPlace
	victims []*hvPod
}

// hvOn is a pod that is on a node in some (real or imagined) state of the cluster.
type hvOn struct {
	pod         *hvPod
	node        string
	terminating bool
}

type hvModel struct {
	now, seq int
	nodes    []berth.Node
	pods     []*hvPod // in order of creation, gone pods removed
	gangs    []*hvGang
	waited   map[*hvPod]bool // only for the statistics
	cov      map[string]int  // coverage counters, may be nil
}

func hvNewModel() *hvModel { return &hvModel{waited: map[*hvPod]bool{}} }

func (m *hvModel) hit(key string) {
	if m.cov != nil {
		m.cov[key]++
	}
}

// --- section 1: copies, selectors, domains ---

func hvCopyNode(n berth.Node) berth.Node {
	n.Labels = maps.Clone(n.Labels)
	n.Taints = slices.Clone(n.Taints)
	return n
}

func hvCopyTerms(ts []berth.Term) []berth.Term {
	ts = slices.Clone(ts)
	for i := range ts {
		ts[i].Selector = maps.Clone(ts[i].Selector)
	}
	return ts
}

func hvCopyPod(p berth.Pod) berth.Pod {
	p.Labels = maps.Clone(p.Labels)
	p.NodeSelector = maps.Clone(p.NodeSelector)
	p.Tolerations = slices.Clone(p.Tolerations)
	p.Affinity = hvCopyTerms(p.Affinity)
	p.AntiAffinity = hvCopyTerms(p.AntiAffinity)
	p.Spread = slices.Clone(p.Spread)
	for i := range p.Spread {
		p.Spread[i].Selector = maps.Clone(p.Spread[i].Selector)
	}
	return p
}

// Section 1: a selector matches labels that contain all its pairs.
func hvMatches(selector, labels map[string]string) bool {
	for k, v := range selector {
		if got, ok := labels[k]; !ok || got != v {
			return false
		}
	}
	return true
}

func (m *hvModel) node(name string) (int, bool) {
	for i := range m.nodes {
		if m.nodes[i].Name == name {
			return i, true
		}
	}
	return 0, false
}

// Section 1: the domain of a node for a key; a node without the label has none.
func (m *hvModel) domain(node, key string) (string, bool) {
	i, ok := m.node(node)
	if !ok {
		return "", false
	}
	v, ok := m.nodes[i].Labels[key]
	return v, ok
}

// --- section 3 rule 1 and 2 ---

func hvNodeAdmits(n berth.Node, p berth.Pod) bool {
	if n.Cordoned {
		return false
	}
	for _, taint := range n.Taints {
		if !slices.Contains(p.Tolerations, taint) {
			return false
		}
	}
	return hvMatches(p.NodeSelector, n.Labels)
}

func hvUsed(state []hvOn, node string) (cpu, mem int) {
	for _, o := range state {
		if o.node == node {
			cpu += o.pod.spec.CPU
			mem += o.pod.spec.Memory
		}
	}
	return
}

// --- section 3 rule 3 ---

func (m *hvModel) affinityHolds(state []hvOn, self int) bool {
	p, node := state[self].pod.spec, state[self].node
	for _, t := range p.Affinity {
		d, ok := m.domain(node, t.TopologyKey)
		if !ok {
			return false
		}
		anywhere, near := false, false
		for i, o := range state {
			// Section 2: labels of terminating pods do not count for affinity.
			if i == self || o.terminating || !hvMatches(t.Selector, o.pod.spec.Labels) {
				continue
			}
			anywhere = true
			if od, ok := m.domain(o.node, t.TopologyKey); ok && od == d {
				near = true
			}
		}
		if near {
			continue
		}
		if !anywhere && hvMatches(t.Selector, p.Labels) {
			m.hit("rule: self-affinity escape used")
			continue
		}
		return false
	}
	return true
}

// --- section 3 rule 4 ---

func (m *hvModel) antiHolds(state []hvOn, self int) bool {
	p, node := state[self].pod.spec, state[self].node
	for _, t := range p.AntiAffinity {
		d, ok := m.domain(node, t.TopologyKey)
		if !ok {
			continue
		}
		for i, o := range state {
			if i == self || !hvMatches(t.Selector, o.pod.spec.Labels) {
				continue
			}
			if od, ok := m.domain(o.node, t.TopologyKey); ok && od == d {
				return false
			}
		}
	}
	for i, o := range state {
		if i == self {
			continue
		}
		for _, t := range o.pod.spec.AntiAffinity {
			if !hvMatches(t.Selector, p.Labels) {
				continue
			}
			d, ok1 := m.domain(node, t.TopologyKey)
			od, ok2 := m.domain(o.node, t.TopologyKey)
			if ok1 && ok2 && d == od {
				return false
			}
		}
	}
	return true
}

// --- section 5 ---

func (m *hvModel) spreadHolds(state []hvOn, self int) bool {
	p, node := state[self].pod.spec, state[self].node
	for _, s := range p.Spread {
		eligible := func(name string) (string, bool) {
			i, ok := m.node(name)
			if !ok || !hvMatches(p.NodeSelector, m.nodes[i].Labels) {
				return "", false
			}
			v, ok := m.nodes[i].Labels[s.TopologyKey]
			return v, ok
		}
		d, ok := eligible(node)
		if !ok {
			return false
		}
		counts := map[string]int{}
		for _, n := range m.nodes {
			if v, ok := eligible(n.Name); ok {
				counts[v] += 0
			}
		}
		for _, o := range state {
			if o.terminating || !hvMatches(s.Selector, o.pod.spec.Labels) {
				continue
			}
			if v, ok := eligible(o.node); ok {
				counts[v]++
			}
		}
		minimum := -1
		for _, c := range counts {
			if minimum < 0 || c < minimum {
				minimum = c
			}
		}
		if len(counts) < s.MinDomains {
			if minimum > 0 && counts[d]-minimum <= s.MaxSkew && counts[d] > s.MaxSkew {
				m.hit("rule: MinDomains forced the minimum to 0")
			}
			minimum = 0
		}
		if counts[d]-minimum > s.MaxSkew {
			return false
		}
	}
	return true
}

// valid judges section 3 rules 1-5 for the placement on top of the given state.
// It returns "" or the first rule that is broken.
func (m *hvModel) valid(world []hvOn, places []hvPlace) string {
	state := slices.Clone(world)
	for _, pl := range places {
		state = append(state, hvOn{pod: pl.pod, node: pl.node})
	}
	for k, pl := range places {
		self := len(world) + k
		i, ok := m.node(pl.node)
		if !ok || !hvNodeAdmits(m.nodes[i], pl.pod.spec) {
			return "node"
		}
		cpu, mem := hvUsed(state, pl.node)
		if cpu > m.nodes[i].CPU || mem > m.nodes[i].Memory {
			return "resources"
		}
		if !m.affinityHolds(state, self) {
			return "affinity"
		}
		if !m.antiHolds(state, self) {
			return "anti-affinity"
		}
		if !m.spreadHolds(state, self) {
			return "spread"
		}
	}
	return ""
}

// --- section 2: what is in the cluster ---

// world is the cluster as it is, optionally with some running pods taken away.
func (m *hvModel) world(without map[*hvPod]bool) []hvOn {
	var w []hvOn
	for _, p := range m.pods {
		if p.phase != berth.Pending && !without[p] {
			w = append(w, hvOn{p, p.node, p.phase == berth.Terminating})
		}
	}
	return w
}

// Section 4: nodes by free CPU, most first, among equals by name.
func (m *hvModel) ranks(world []hvOn) []string {
	free := map[string]int{}
	var names []string
	for _, n := range m.nodes {
		cpu, _ := hvUsed(world, n.Name)
		free[n.Name] = n.CPU - cpu
		names = append(names, n.Name)
	}
	slices.SortFunc(names, func(a, b string) int {
		if free[a] != free[b] {
			return free[b] - free[a]
		}
		return strings.Compare(a, b)
	})
	return names
}

// --- sections 3, 4 and 6: the choice of a placement ---

// hvBetter is the preference of section 6. A choice holds, for every member in
// order of creation, the rank of its node, or pending (= number of nodes).
func hvBetter(a, b []int, pending int) bool {
	count := func(c []int) (n int) {
		for _, r := range c {
			if r != pending {
				n++
			}
		}
		return
	}
	if x, y := count(a), count(b); x != y {
		return x > y
	}
	return slices.Compare(a, b) < 0
}

// choose tries every assignment of the members to "a node or none". With
// anyOne it stops at the first valid one, when only existence matters.
func (m *hvModel) choose(members []*hvPod, need int, world []hvOn, ahead []hvPlace, anyOne bool) ([]hvPlace, bool) {
	rank := m.ranks(world)
	pending := len(rank)
	nominatedWorld := slices.Clone(world)
	for _, pl := range ahead {
		nominatedWorld = append(nominatedWorld, hvOn{pod: pl.pod, node: pl.node})
	}
	choice := make([]int, len(members))
	var best []int
	var bestPlaces []hvPlace
	var places []hvPlace
	var walk func(i int)
	walk = func(i int) {
		if anyOne && best != nil {
			return
		}
		if i == len(members) {
			if len(places) < need || (best != nil && !hvBetter(choice, best, pending)) {
				return
			}
			actual := m.valid(world, places)
			if len(ahead) > 0 {
				nominated := m.valid(nominatedWorld, places)
				if actual == "" && nominated != "" {
					m.hit("nomination: rejected a placement valid as the cluster is")
				}
				if actual != "" && nominated == "" {
					m.hit("nomination: placement valid only with nominated pods")
				}
				if nominated != "" && actual == "" {
					return
				}
			}
			if actual != "" {
				m.hit("reject: " + actual)
				return
			}
			best = slices.Clone(choice)
			bestPlaces = slices.Clone(places)
			return
		}
		p := members[i]
		for r, name := range rank {
			// Pruning only by rules 1 and 2, which no later member can repair.
			k, _ := m.node(name)
			n := m.nodes[k]
			if !hvNodeAdmits(n, p.spec) {
				m.hit("reject: node")
				continue
			}
			cpu, mem := hvUsed(world, name)
			for _, pl := range places {
				if pl.node == name {
					cpu += pl.pod.spec.CPU
					mem += pl.pod.spec.Memory
				}
			}
			if cpu+p.spec.CPU > n.CPU || mem+p.spec.Memory > n.Memory {
				m.hit("reject: resources")
				continue
			}
			choice[i] = r
			places = append(places, hvPlace{p, name})
			walk(i + 1)
			places = places[:len(places)-1]
		}
		choice[i] = pending
		walk(i + 1)
	}
	walk(0)
	return bestPlaces, best != nil
}

// --- section 4: units ---

type hvUnit struct {
	pod  *hvPod // a pod without a gang
	gang *hvGang
}

func (u hvUnit) priority() int {
	if u.gang != nil {
		return u.gang.spec.Priority
	}
	return u.pod.spec.Priority
}

func (u hvUnit) created() int {
	if u.gang != nil {
		return u.gang.seq
	}
	return u.pod.seq
}

func (u hvUnit) nom() **hvNomination {
	if u.gang != nil {
		return &u.gang.nom
	}
	return &u.pod.nom
}

// Section 4: queue order.
func hvAhead(a, b hvUnit) bool {
	if a.priority() != b.priority() {
		return a.priority() > b.priority()
	}
	return a.created() < b.created()
}

// members returns the pending and the running members in order of creation.
func (m *hvModel) members(g *hvGang) (pending, running []*hvPod) {
	for _, p := range m.pods {
		if p.gang != g {
			continue
		}
		switch p.phase {
		case berth.Pending:
			pending = append(pending, p)
		case berth.Running:
			running = append(running, p)
		}
	}
	return
}

func (m *hvModel) complete(g *hvGang) bool {
	pending, running := m.members(g)
	return len(pending)+len(running) >= g.spec.MinMember
}

func (m *hvModel) units() []hvUnit {
	var us []hvUnit
	for _, p := range m.pods {
		if p.phase == berth.Pending && p.gang == nil {
			us = append(us, hvUnit{pod: p})
		}
	}
	for _, g := range m.gangs {
		if pending, _ := m.members(g); len(pending) > 0 && m.complete(g) {
			us = append(us, hvUnit{gang: g})
		}
	}
	sort.Slice(us, func(i, j int) bool { return hvAhead(us[i], us[j]) })
	return us
}

// --- section 4: nominations ---

// expire ends the nominations that lost a pod, a node or completeness.
func (m *hvModel) expire() {
	check := func(u hvUnit) {
		nom := *u.nom()
		if nom == nil {
			return
		}
		why := ""
		for _, pl := range nom.places {
			if !slices.Contains(m.pods, pl.pod) {
				why = "pod removed"
			}
			if _, ok := m.node(pl.node); !ok {
				why = "node removed"
			}
		}
		if u.gang != nil && !m.complete(u.gang) {
			why = "gang incomplete"
		}
		if why != "" {
			m.hit("nomination ends: " + why)
			*u.nom() = nil
		}
	}
	for _, p := range m.pods {
		if p.gang == nil {
			check(hvUnit{pod: p})
		}
	}
	for _, g := range m.gangs {
		check(hvUnit{gang: g})
	}
}

// --- section 2: the life of a pod ---

func (m *hvModel) remove(p *hvPod) {
	m.pods = slices.DeleteFunc(slices.Clone(m.pods), func(q *hvPod) bool { return q == p })
}

// end is what DeletePod does.
func (m *hvModel) end(p *hvPod) {
	switch {
	case p.phase == berth.Pending:
		m.remove(p)
	case p.phase == berth.Running && p.spec.Grace == 0:
		m.remove(p)
	case p.phase == berth.Running:
		p.phase = berth.Terminating
		p.until = m.now + p.spec.Grace
		p.gang = nil
	}
}

// --- section 1: calls ---

func (m *hvModel) AddNode(n berth.Node) error {
	if n.Name == "" || n.CPU < 0 || n.Memory < 0 {
		return berth.ErrInvalid
	}
	if _, ok := m.node(n.Name); ok {
		return berth.ErrExists
	}
	m.nodes = append(m.nodes, hvCopyNode(n))
	sort.Slice(m.nodes, func(i, j int) bool { return m.nodes[i].Name < m.nodes[j].Name })
	return nil
}

func (m *hvModel) UpdateNode(n berth.Node) error {
	if n.Name == "" || n.CPU < 0 || n.Memory < 0 {
		return berth.ErrInvalid
	}
	i, ok := m.node(n.Name)
	if !ok {
		return berth.ErrNotFound
	}
	m.nodes[i] = hvCopyNode(n)
	return nil
}

func (m *hvModel) RemoveNode(name string) error {
	if name == "" {
		return berth.ErrInvalid
	}
	i, ok := m.node(name)
	if !ok {
		return berth.ErrNotFound
	}
	m.nodes = slices.Delete(m.nodes, i, i+1)
	for _, p := range slices.Clone(m.pods) {
		if p.phase != berth.Pending && p.node == name {
			m.remove(p)
		}
	}
	m.expire()
	return nil
}

func (m *hvModel) pod(name string) *hvPod {
	for _, p := range m.pods {
		if p.spec.Name == name {
			return p
		}
	}
	return nil
}

func (m *hvModel) gang(name string) *hvGang {
	for _, g := range m.gangs {
		if g.spec.Name == name {
			return g
		}
	}
	return nil
}

func hvBadPod(p berth.Pod) bool {
	if p.Name == "" || p.CPU < 0 || p.Memory < 0 || p.Grace < 0 {
		return true
	}
	for _, t := range slices.Concat(p.Affinity, p.AntiAffinity) {
		if t.TopologyKey == "" {
			return true
		}
	}
	for _, s := range p.Spread {
		if s.TopologyKey == "" || s.MaxSkew < 1 || s.MinDomains < 0 {
			return true
		}
	}
	return false
}

func (m *hvModel) CreatePod(p berth.Pod) error {
	var g *hvGang
	if p.Gang != "" {
		g = m.gang(p.Gang)
	}
	if hvBadPod(p) || (g != nil && g.spec.Priority != p.Priority) {
		return berth.ErrInvalid
	}
	if m.pod(p.Name) != nil {
		return berth.ErrExists
	}
	if p.Gang != "" && g == nil {
		return berth.ErrNotFound
	}
	m.seq++
	m.pods = append(m.pods, &hvPod{spec: hvCopyPod(p), phase: berth.Pending, seq: m.seq, gang: g})
	return nil
}

func (m *hvModel) DeletePod(name string) error {
	if name == "" {
		return berth.ErrInvalid
	}
	p := m.pod(name)
	if p == nil {
		return berth.ErrNotFound
	}
	m.end(p)
	m.expire()
	return nil
}

func (m *hvModel) CreateGang(g berth.Gang) error {
	if g.Name == "" || g.MinMember < 1 {
		return berth.ErrInvalid
	}
	if m.gang(g.Name) != nil {
		return berth.ErrExists
	}
	m.seq++
	m.gangs = append(m.gangs, &hvGang{spec: g, seq: m.seq})
	return nil
}

func (m *hvModel) DeleteGang(name string) error {
	if name == "" {
		return berth.ErrInvalid
	}
	g := m.gang(name)
	if g == nil {
		return berth.ErrNotFound
	}
	for _, p := range slices.Clone(m.pods) {
		if p.gang == g {
			m.end(p)
		}
	}
	m.gangs = slices.DeleteFunc(slices.Clone(m.gangs), func(q *hvGang) bool { return q == g })
	m.expire()
	return nil
}

func (m *hvModel) Advance(ticks int) error {
	if ticks < 0 {
		return berth.ErrInvalid
	}
	m.now += ticks
	for _, p := range slices.Clone(m.pods) {
		if p.phase == berth.Terminating && p.until <= m.now {
			m.remove(p)
		}
	}
	return nil
}

// --- section 4: Settle ---

func (m *hvModel) Settle() []berth.Event {
	var events []berth.Event
	for round := 0; ; round++ {
		if round > 1000 {
			panic("model: Settle does not end")
		}
		changed := false
		for _, u := range m.units() {
			if m.consider(u, &events) {
				changed = true
				break
			}
		}
		if !changed {
			break
		}
	}
	for _, u := range m.units() {
		if u.gang != nil {
			u.gang.waited = true
		} else {
			m.waited[u.pod] = true
		}
	}
	return events
}

// consider reports whether anything changed.
func (m *hvModel) consider(u hvUnit, events *[]berth.Event) bool {
	var members []*hvPod
	need := 1
	if u.gang != nil {
		pending, running := m.members(u.gang)
		members = pending
		need = max(u.gang.spec.MinMember-len(running), 1) // section 6
	} else {
		members = []*hvPod{u.pod}
	}
	var ahead []hvPlace // section 4: nominations of the units ahead
	for _, v := range m.units() {
		if nom := *v.nom(); nom != nil && hvAhead(v, u) {
			ahead = append(ahead, nom.places...)
		}
	}
	// Step 1.
	if places, ok := m.choose(members, need, m.world(nil), ahead, false); ok {
		m.statPlaced(u, members, places, ahead)
		for _, pl := range places {
			pl.pod.phase, pl.pod.node = berth.Running, pl.node
			*events = append(*events, berth.Event{Kind: berth.Bound, Pod: pl.pod.spec.Name, Node: pl.node})
		}
		if *u.nom() != nil {
			m.hit("nomination ends: unit placed")
		}
		*u.nom() = nil
		return true
	}
	// Step 2.
	nom := *u.nom()
	if nom != nil {
		for _, v := range nom.victims {
			if slices.Contains(m.pods, v) {
				m.hit("nomination: waiting for victims")
				return false
			}
		}
	}
	// Step 3.
	ended := nom != nil
	if ended {
		m.hit("nomination ends: victims gone and no room")
		*u.nom() = nil
	}
	return m.evict(u, members, need, ahead, events) || ended
}

type hvBlock struct {
	pods     []*hvPod // in order of creation
	priority int
	core     *hvBlock // for a surplus member of a gang, the core of the gang
	back     bool
}

// Sections 4 and 6: the blocks of running pods below the priority.
func (m *hvModel) blocks(priority int) []*hvBlock {
	var blocks []*hvBlock
	for _, p := range m.pods {
		if p.phase == berth.Running && p.gang == nil && p.spec.Priority < priority {
			blocks = append(blocks, &hvBlock{pods: []*hvPod{p}, priority: p.spec.Priority})
		}
	}
	for _, g := range m.gangs {
		_, running := m.members(g)
		if len(running) == 0 || g.spec.Priority >= priority {
			continue
		}
		k := min(g.spec.MinMember, len(running))
		core := &hvBlock{pods: running[:k], priority: g.spec.Priority}
		blocks = append(blocks, core)
		for _, p := range running[k:] {
			blocks = append(blocks, &hvBlock{pods: []*hvPod{p}, priority: g.spec.Priority, core: core})
		}
	}
	sort.Slice(blocks, func(i, j int) bool {
		if blocks[i].priority != blocks[j].priority {
			return blocks[i].priority > blocks[j].priority
		}
		return blocks[i].pods[0].seq < blocks[j].pods[0].seq
	})
	return blocks
}

func (m *hvModel) evict(u hvUnit, members []*hvPod, need int, ahead []hvPlace, events *[]berth.Event) bool {
	if u.gang != nil {
		if _, running := m.members(u.gang); len(running) >= u.gang.spec.MinMember {
			m.hit("eviction: gang has MinMember running, may not evict")
			return false
		}
	}
	blocks := m.blocks(u.priority())
	if len(blocks) == 0 {
		return false
	}
	out := map[*hvPod]bool{}
	for _, b := range blocks {
		for _, p := range b.pods {
			out[p] = true
		}
	}
	exists := func() bool {
		_, ok := m.choose(members, need, m.world(out), ahead, true)
		return ok
	}
	// Point 1.
	if !exists() {
		m.hit("eviction: hopeless even without all blocks")
		return false
	}
	// Point 2.
	for _, b := range blocks {
		if b.core != nil && !b.core.back {
			m.hit("gang victim: surplus stays out with its core")
			continue
		}
		for _, p := range b.pods {
			delete(out, p)
		}
		if exists() {
			b.back = true
			if b.core != nil {
				m.hit("gang victim: surplus put back")
			}
		} else {
			for _, p := range b.pods {
				out[p] = true
			}
		}
	}
	// Point 3.
	places, ok := m.choose(members, need, m.world(out), ahead, false)
	if !ok {
		panic("model: no placement although the blocks were put back with one")
	}
	var victims []*hvPod
	for _, p := range m.pods {
		if out[p] {
			victims = append(victims, p)
		}
	}
	m.statEvicted(u, blocks, out)
	for _, v := range victims {
		*events = append(*events, berth.Event{Kind: berth.Evicted, Pod: v.spec.Name, Node: v.node})
		m.end(v)
	}
	*u.nom() = &hvNomination{places: places, victims: victims}
	for _, pl := range places {
		*events = append(*events, berth.Event{Kind: berth.Nominated, Pod: pl.pod.spec.Name, Node: pl.node})
	}
	m.expire()
	return true
}

// --- statistics only ---

func (m *hvModel) statPlaced(u hvUnit, members []*hvPod, places, ahead []hvPlace) {
	if m.cov == nil {
		return
	}
	spread := false
	for _, pl := range places {
		spread = spread || len(pl.pod.spec.Spread) > 0
	}
	if spread {
		m.hit("bound: with spread constraints")
	}
	if *u.nom() != nil {
		m.hit("bound: a nominated unit")
	}
	if u.gang == nil {
		m.hit("bound: single pod")
		if m.waited[u.pod] {
			m.hit("bound: single pod that had waited")
		}
		if places[0].node != m.ranks(m.world(nil))[0] {
			m.hit("bound: single pod not on the best-ranked node")
		}
		return
	}
	m.hit("bound: gang")
	if u.gang.waited {
		m.hit("bound: gang that had waited")
	}
	if len(places) < len(members) {
		m.hit("bound: gang partially")
	}
	if _, running := m.members(u.gang); len(running) > 0 {
		m.hit("bound: more members of a running gang")
	}
	// Would first fit, member by member, have ended elsewhere?
	var greedy []hvPlace
	world := m.world(nil)
	for _, p := range members {
		for _, name := range m.ranks(world) {
			try := append(slices.Clone(greedy), hvPlace{p, name})
			if m.valid(world, try) == "" {
				greedy = try
				break
			}
		}
	}
	if !slices.Equal(greedy, places) && len(ahead) == 0 {
		m.hit("bound: gang where greedy first fit differs")
	}
}

func (m *hvModel) statEvicted(u hvUnit, blocks []*hvBlock, out map[*hvPod]bool) {
	if m.cov == nil {
		return
	}
	if u.gang != nil {
		m.hit("eviction: by a gang")
	} else {
		m.hit("eviction: by a single pod")
	}
	for _, b := range blocks {
		if !out[b.pods[0]] {
			continue
		}
		switch {
		case b.core != nil:
			m.hit("gang victim: surplus member")
		case len(b.pods) > 1:
			m.hit("gang victim: core of several")
		case b.pods[0].gang != nil:
			m.hit("gang victim: core of one")
		}
		if b.pods[0].spec.Grace > 0 {
			m.hit("eviction: victim with grace")
		}
	}
}

// --- section 1: queries ---

func (m *hvModel) Now() int { return m.now }

func (m *hvModel) info(p *hvPod) berth.PodInfo {
	info := berth.PodInfo{Name: p.spec.Name, Phase: p.phase, Node: p.node}
	nom := p.nom
	if p.gang != nil {
		nom = p.gang.nom
	}
	if nom != nil {
		for _, pl := range nom.places {
			if pl.pod == p {
				info.Nominated = pl.node
			}
		}
	}
	return info
}

func (m *hvModel) Pod(name string) (berth.PodInfo, bool) {
	if p := m.pod(name); p != nil {
		return m.info(p), true
	}
	return berth.PodInfo{}, false
}

func (m *hvModel) Pods() []berth.PodInfo {
	var out []berth.PodInfo
	for _, p := range m.pods {
		out = append(out, m.info(p))
	}
	return out
}

func (m *hvModel) Nodes() []berth.NodeInfo {
	var out []berth.NodeInfo
	for _, n := range m.nodes {
		cpu, mem := hvUsed(m.world(nil), n.Name)
		out = append(out, berth.NodeInfo{Name: n.Name, FreeCPU: n.CPU - cpu, FreeMemory: n.Memory - mem})
	}
	return out
}

func (m *hvModel) Gang(name string) (berth.GangInfo, bool) {
	g := m.gang(name)
	if g == nil {
		return berth.GangInfo{}, false
	}
	pending, running := m.members(g)
	return berth.GangInfo{Name: name, Pending: len(pending), Running: len(running)}, true
}
