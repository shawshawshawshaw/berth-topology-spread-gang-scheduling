// Random call sequences, run against the cluster under test and against the
// model side by side. HIDDEN_SEED selects the sequences, HV_STATS=1 prints how
// often the model went through the interesting branches.
package tests

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"berth"
)

// The amount of work is fixed, never cut off by time, so that a seed always
// means the same calls.
const (
	hvSequences = 9000
	hvSteps     = 60
	// Sequences with a larger gang of alike members, after the others. The
	// model is slower on them, so there are fewer.
	hvAlikeSequences = 300
)

var (
	hvNodeNames = []string{"n0", "n1", "n2", "n3", "n4"}
	hvGangNames = []string{"g0", "g1", "g2"}
	hvPodNames  = []string{"p0", "p1", "p2", "p3", "p4", "p5", "p6", "p7", "p8", "p9", "p10", "p11"}
)

// --- one call ---

type hvOp struct {
	call     string
	node     berth.Node
	pod      berth.Pod
	gang     berth.Gang
	name     string
	ticks    int
	scribble bool // the caller overwrites what it passed, after the call
}

func hvScribbleMap(m map[string]string) {
	for k := range m {
		m[k] = "scribbled"
	}
	if m != nil {
		m["zone"] = "zz"
		m["app"] = "zz"
	}
}

func hvScribbleTerms(ts []berth.Term) {
	for i := range ts {
		hvScribbleMap(ts[i].Selector)
		ts[i] = berth.Term{TopologyKey: "scribbled"}
	}
}

func hvScribblePod(p berth.Pod) {
	hvScribbleMap(p.Labels)
	hvScribbleMap(p.NodeSelector)
	for i := range p.Tolerations {
		p.Tolerations[i] = "scribbled"
	}
	hvScribbleTerms(p.Affinity)
	hvScribbleTerms(p.AntiAffinity)
	for i := range p.Spread {
		hvScribbleMap(p.Spread[i].Selector)
		p.Spread[i] = berth.Spread{TopologyKey: "scribbled", MaxSkew: 99}
	}
}

func hvApply(s hvSystem, op hvOp) (events []berth.Event, err error) {
	switch op.call {
	case "AddNode", "UpdateNode":
		n := hvCopyNode(op.node)
		if op.call == "AddNode" {
			err = s.AddNode(n)
		} else {
			err = s.UpdateNode(n)
		}
		if op.scribble {
			hvScribbleMap(n.Labels)
			for i := range n.Taints {
				n.Taints[i] = "scribbled"
			}
		}
	case "RemoveNode":
		err = s.RemoveNode(op.name)
	case "CreatePod":
		p := hvCopyPod(op.pod)
		err = s.CreatePod(p)
		if op.scribble {
			hvScribblePod(p)
		}
	case "DeletePod":
		err = s.DeletePod(op.name)
	case "CreateGang":
		err = s.CreateGang(op.gang)
	case "DeleteGang":
		err = s.DeleteGang(op.name)
	case "Advance":
		err = s.Advance(op.ticks)
	case "Settle":
		events = s.Settle()
	}
	return
}

func hvLiteral(v any) string {
	rv := reflect.ValueOf(v)
	var parts []string
	for i := range rv.NumField() {
		if f := rv.Field(i); !f.IsZero() {
			parts = append(parts, fmt.Sprintf("%s: %#v", rv.Type().Field(i).Name, f.Interface()))
		}
	}
	return rv.Type().String() + "{" + strings.Join(parts, ", ") + "}"
}

func (op hvOp) String() string {
	var s string
	switch op.call {
	case "AddNode", "UpdateNode":
		s = "c." + op.call + "(" + hvLiteral(op.node) + ")"
	case "CreatePod":
		s = "c.CreatePod(" + hvLiteral(op.pod) + ")"
	case "CreateGang":
		s = "c.CreateGang(" + hvLiteral(op.gang) + ")"
	case "Advance":
		s = fmt.Sprintf("c.Advance(%d)", op.ticks)
	case "Settle":
		s = "c.Settle()"
	default:
		s = fmt.Sprintf("c.%s(%q)", op.call, op.name)
	}
	if op.scribble {
		s += " // afterwards the caller overwrites the maps and slices it passed"
	}
	return s
}

// --- comparison ---

func hvCompare(want, got hvSystem) string {
	if w, g := want.Now(), got.Now(); w != g {
		return fmt.Sprintf("Now(): expected %d, got %d", w, g)
	}
	wp, gp := want.Pods(), got.Pods()
	if !slices.Equal(wp, gp) {
		return fmt.Sprintf("Pods():\n  expected %v\n  got      %v", wp, gp)
	}
	clear(gp) // a returned slice belongs to the caller
	wn, gn := want.Nodes(), got.Nodes()
	if !slices.Equal(wn, gn) {
		return fmt.Sprintf("Nodes():\n  expected %v\n  got      %v", wn, gn)
	}
	clear(gn)
	for _, name := range hvGangNames {
		w, wok := want.Gang(name)
		g, gok := got.Gang(name)
		if wok != gok || wok && w != g {
			return fmt.Sprintf("Gang(%q): expected %+v %v, got %+v %v", name, w, wok, g, gok)
		}
	}
	for _, name := range hvPodNames {
		w, wok := want.Pod(name)
		g, gok := got.Pod(name)
		if wok != gok || wok && w != g {
			return fmt.Sprintf("Pod(%q): expected %+v %v, got %+v %v", name, w, wok, g, gok)
		}
	}
	return ""
}

type hvFailure struct {
	ops     []hvOp
	what    string
	inModel bool // the reference itself broke: a bug of the test
}

// hvPlay asks next for calls until it has none, and returns the first
// difference, panic or hang.
func hvPlay(next func(*hvModel) (hvOp, bool), cov map[string]int, limit time.Duration) *hvFailure {
	var mu sync.Mutex
	var ops []hvOp
	inModel := true
	side := func(model bool) {
		mu.Lock()
		inModel = model
		mu.Unlock()
	}
	done := make(chan string, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Sprintf("panic: %v", r)
			}
		}()
		m := hvNewModel()
		m.cov = cov
		side(false)
		c := berth.New()
		for {
			side(true)
			op, ok := next(m)
			if !ok {
				break
			}
			mu.Lock()
			ops = append(ops, op)
			mu.Unlock()
			wantEvents, wantErr := hvApply(m, op)
			if cov != nil {
				for _, e := range wantEvents {
					cov["event: "+string(e.Kind)]++
				}
				if wantErr != nil {
					cov["error: "+wantErr.Error()]++
				}
				cov["call: "+op.call]++
			}
			side(false)
			gotEvents, gotErr := hvApply(c, op)
			// Errors must be returned as they are, so == and not errors.Is.
			if gotErr != wantErr {
				done <- fmt.Sprintf("error: expected %v, got %v", wantErr, gotErr)
				return
			}
			if !slices.Equal(wantEvents, gotEvents) {
				done <- fmt.Sprintf("events of Settle:\n  expected %v\n  got      %v", wantEvents, gotEvents)
				return
			}
			if diff := hvCompare(m, c); diff != "" {
				done <- diff
				return
			}
		}
		done <- ""
	}()
	var what string
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case what = <-done:
	case <-timer.C:
		what = "no return within " + limit.String() + " (endless loop or deadlock?)"
	}
	if what == "" {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	return &hvFailure{ops: slices.Clone(ops), what: what, inModel: inModel}
}

// hvShrink removes calls, in ever smaller chunks, while some failure remains.
func hvShrink(f *hvFailure) *hvFailure {
	deadline := time.Now().Add(20 * time.Second)
	replay := func(ops []hvOp) *hvFailure {
		i := 0
		return hvPlay(func(*hvModel) (hvOp, bool) {
			if i == len(ops) {
				return hvOp{}, false
			}
			i++
			return ops[i-1], true
		}, nil, 2*time.Second)
	}
	for chunk := max(len(f.ops)/2, 1); ; chunk = max(chunk/2, 1) {
		removed := false
		for i := 0; i < len(f.ops) && time.Now().Before(deadline); {
			candidate := slices.Concat(f.ops[:i], f.ops[min(i+chunk, len(f.ops)):])
			if g := replay(candidate); g != nil && !g.inModel {
				f, removed = g, true
			} else {
				i += chunk
			}
		}
		if time.Now().After(deadline) || (chunk == 1 && !removed) {
			return f
		}
	}
}

// --- generation ---

type hvProfile struct {
	name                           string
	nodes, cpu, gangs              int
	gangPod                        int // percent of new pods that join a gang
	aff, anti, spread, sel         int // percent of new pods with such a rule
	grace, prio, gangPrio          []int
	create, del, settle, advance   int // weights of the calls
	gangOp, nodeOp, invalid, early int // early: pods created before the random part

	alike bool // one gang, whose members differ in their names only
}

// hvAlikeProfile: up to 5 alike members on 4 or 5 nodes, nearly all of them
// with spread constraints, among a few other pods.
var hvAlikeProfile = hvProfile{name: "alike", alike: true, nodes: 5, cpu: 5, gangs: 1, gangPod: 70,
	aff: 0, anti: 8, spread: 95, sel: 10, grace: []int{0, 0, 0, 1, 2}, prio: []int{0, 0, 1, 2}, gangPrio: []int{0, 1, 1},
	create: 44, del: 10, settle: 32, advance: 6, gangOp: 2, nodeOp: 8, invalid: 0, early: 3}

var hvProfiles = []hvProfile{
	{name: "spread", nodes: 5, cpu: 6, gangs: 1, gangPod: 20, aff: 5, anti: 5, spread: 75, sel: 25,
		grace: []int{0, 0, 0, 1, 2}, prio: []int{0, 0, 0, 1}, gangPrio: []int{0, 1},
		create: 36, del: 12, settle: 34, advance: 8, gangOp: 3, nodeOp: 8, invalid: 1},
	{name: "joint", nodes: 4, cpu: 6, gangs: 2, gangPod: 80, aff: 30, anti: 25, spread: 35, sel: 10,
		grace: []int{0, 0, 0, 1, 2}, prio: []int{0, 0, 1}, gangPrio: []int{0, 0, 1},
		create: 42, del: 11, settle: 32, advance: 5, gangOp: 5, nodeOp: 5, invalid: 1},
	{name: "preempt", nodes: 3, cpu: 5, gangs: 2, gangPod: 45, aff: 8, anti: 12, spread: 15, sel: 5,
		grace: []int{0, 0, 0, 0, 1, 2, 3}, prio: []int{0, 0, 1, 2, 3}, gangPrio: []int{1, 2, 3},
		create: 40, del: 8, settle: 36, advance: 10, gangOp: 4, nodeOp: 3, invalid: 1, early: 4},
	{name: "victims", nodes: 3, cpu: 5, gangs: 2, gangPod: 65, aff: 8, anti: 8, spread: 15, sel: 5,
		grace: []int{0, 0, 0, 1, 2}, prio: []int{1, 2, 3}, gangPrio: []int{0, 0, 1},
		create: 42, del: 9, settle: 34, advance: 8, gangOp: 3, nodeOp: 3, invalid: 1, early: 5},
	{name: "nominate", nodes: 3, cpu: 4, gangs: 2, gangPod: 40, aff: 18, anti: 18, spread: 30, sel: 8,
		grace: []int{1, 2, 2, 3, 3, 0}, prio: []int{0, 0, 1, 2, 3}, gangPrio: []int{1, 2, 3},
		create: 37, del: 10, settle: 34, advance: 13, gangOp: 3, nodeOp: 6, invalid: 1, early: 4},
	{name: "chaos", nodes: 5, cpu: 5, gangs: 2, gangPod: 45, aff: 20, anti: 20, spread: 30, sel: 20,
		grace: []int{0, 0, 1, 2, 3, 5}, prio: []int{-1, 0, 1, 2, 3}, gangPrio: []int{0, 1, 2},
		create: 30, del: 12, settle: 25, advance: 8, gangOp: 8, nodeOp: 17, invalid: 12},
	{name: "wakeup", nodes: 3, cpu: 3, gangs: 2, gangPod: 45, aff: 25, anti: 30, spread: 40, sel: 15,
		grace: []int{0, 0, 1, 2}, prio: []int{0, 0, 0, 1}, gangPrio: []int{0, 0, 1},
		create: 32, del: 17, settle: 30, advance: 8, gangOp: 4, nodeOp: 14, invalid: 1},
}

type hvGen struct {
	r         *rand.Rand
	p         hvProfile
	zones     int
	templates map[string]berth.Pod // what the members of a gang mostly look like
	queue     []hvOp
	steps     int
	used      map[string]bool
}

func (g *hvGen) percent(n int) bool    { return g.r.IntN(100) < n }
func (g *hvGen) one(s []string) string { return s[g.r.IntN(len(s))] }
func (g *hvGen) num(s []int) int       { return s[g.r.IntN(len(s))] }
func (g *hvGen) zone() string          { return []string{"a", "b", "c"}[g.r.IntN(g.zones)] }
func (g *hvGen) app() string           { return []string{"x", "x", "x", "y", "y", "z"}[g.r.IntN(6)] }

func (g *hvGen) node(name string) berth.Node {
	n := berth.Node{Name: name, CPU: 2 + g.r.IntN(g.p.cpu-1), Memory: 3 + g.r.IntN(6), Labels: map[string]string{}}
	if g.percent(95) {
		n.Labels["host"] = name
	}
	// With alike members every node has a zone, so that hosts nest in zones.
	if g.percent(82) || g.p.alike {
		n.Labels["zone"] = g.zone()
	}
	if g.percent(35) {
		n.Labels["disk"] = "ssd"
	}
	if g.percent(8) {
		n.Taints = []string{"t"}
	}
	n.Cordoned = g.percent(5)
	return n
}

func (g *hvGen) selector() map[string]string {
	switch {
	case g.percent(8):
		return map[string]string{}
	case g.percent(8):
		return nil
	case g.percent(5):
		return map[string]string{"app": g.app(), "tier": "1"}
	}
	return map[string]string{"app": g.app()}
}

func (g *hvGen) terms(percent int) []berth.Term {
	if !g.percent(percent) {
		return nil
	}
	var ts []berth.Term
	for range 1 + g.r.IntN(8)/7 {
		key := "zone"
		if g.percent(45) {
			key = "host"
		}
		ts = append(ts, berth.Term{Selector: g.selector(), TopologyKey: key})
	}
	return ts
}

// pod draws everything but name, gang and priority.
func (g *hvGen) pod() berth.Pod {
	p := berth.Pod{
		Labels: map[string]string{},
		CPU:    []int{0, 1, 1, 1, 1, 1, 2, 2, 2, 3}[g.r.IntN(10)],
		Memory: []int{0, 0, 0, 0, 0, 1, 1, 1, 2, 2}[g.r.IntN(10)],
		Grace:  g.num(g.p.grace),
	}
	if g.percent(90) {
		p.Labels["app"] = g.app()
	}
	if g.percent(30) {
		p.Labels["tier"] = "1"
	}
	if g.percent(g.p.sel) {
		if g.percent(50) {
			p.NodeSelector = map[string]string{"disk": "ssd"}
		} else {
			p.NodeSelector = map[string]string{"zone": g.zone()}
		}
	}
	if g.percent(15) {
		p.Tolerations = []string{"t"}
	}
	p.Affinity = g.terms(g.p.aff)
	p.AntiAffinity = g.terms(g.p.anti)
	if g.percent(g.p.spread) {
		for range 1 + g.r.IntN(5)/4 {
			s := berth.Spread{Selector: g.selector(), TopologyKey: "zone", MaxSkew: 1}
			if g.percent(60) && p.Labels["app"] != "" {
				s.Selector = map[string]string{"app": p.Labels["app"]}
			}
			if g.percent(30) {
				s.TopologyKey = "host"
			}
			if g.percent(20) {
				s.MaxSkew = 2
			}
			if g.percent(35) {
				s.MinDomains = 1 + g.r.IntN(4)
			}
			p.Spread = append(p.Spread, s)
		}
	}
	return p
}

func (g *hvGen) createGang(name string) hvOp {
	priority := g.num(g.p.gangPrio)
	g.templates[name] = g.pod()
	min := []int{1, 1, 1, 2, 2, 2, 2, 3, 3, 4}[g.r.IntN(10)]
	if g.p.alike {
		min = 2 + g.r.IntN(4)
		g.templates[name] = g.alikeTemplate(g.templates[name])
	}
	return hvOp{call: "CreateGang", gang: berth.Gang{Name: name, MinMember: min, Priority: priority}}
}

// alikeTemplate drops affinity and often gives the members two nested spread
// constraints, hosts within zones, with their own selectors and skews.
func (g *hvGen) alikeTemplate(p berth.Pod) berth.Pod {
	p.Affinity = nil
	if !g.percent(55) {
		return p
	}
	p.Spread = nil
	for _, key := range []string{"zone", "host"} {
		s := berth.Spread{Selector: g.selector(), TopologyKey: key, MaxSkew: 1 + g.r.IntN(5)/4}
		if g.percent(60) && p.Labels["app"] != "" {
			s.Selector = map[string]string{"app": p.Labels["app"]}
		}
		if g.percent(20) {
			s.MinDomains = 1 + g.r.IntN(4)
		}
		p.Spread = append(p.Spread, s)
	}
	return p
}

// createPod returns false when the cluster is as full as it is meant to be.
func (g *hvGen) createPod(m *hvModel) (hvOp, bool) {
	var free []string
	for _, name := range hvPodNames {
		if m.pod(name) == nil {
			free = append(free, name)
		}
	}
	name := g.one(hvPodNames)
	if len(free) > 0 && g.percent(94) {
		name = g.one(free)
	}
	live, pendingMembers := 9, 4 // limits that keep the model fast enough
	if g.p.alike {
		live, pendingMembers = 10, 5
	}
	if len(m.pods) >= live && m.pod(name) == nil {
		return hvOp{}, false
	}
	p := g.pod()
	p.Priority = g.num(g.p.prio)
	if g.percent(g.p.gangPod) {
		gang := g.one(hvGangNames)
		if len(m.gangs) > 0 && g.percent(95) {
			gang = m.gangs[g.r.IntN(len(m.gangs))].spec.Name
		}
		full := false
		if live := m.gang(gang); live != nil {
			pending, _ := m.members(live)
			full = len(pending) >= pendingMembers
			if t, ok := g.templates[gang]; ok && g.p.alike {
				p = hvCopyPod(t)
			} else if ok && g.percent(65) {
				p = hvCopyPod(t)
				if g.percent(15) {
					p.CPU = g.r.IntN(4)
				}
				if g.percent(10) {
					p.Grace = g.num(g.p.grace)
				}
			}
			p.Priority = live.spec.Priority
			if g.percent(2) {
				p.Priority++
			}
		}
		if !full {
			p.Gang = gang
		}
	}
	p.Name = name
	if g.used[name] && m.pod(name) == nil && m.cov != nil {
		m.cov["gen: pod name used again"]++
	}
	g.used[name] = true
	return hvOp{call: "CreatePod", pod: p, scribble: g.percent(15)}, true
}

func (g *hvGen) invalid(m *hvModel) hvOp {
	name := g.one([]string{"", "p0", "p1", "q"})
	bad := g.pod()
	bad.Name = name
	if g.percent(40) {
		bad.Gang = g.one([]string{"g0", "g1", "nope"})
	}
	switch g.r.IntN(12) {
	case 0:
		bad.CPU = -1
	case 1:
		bad.Memory = -1
	case 2:
		bad.Grace = -1
	case 3:
		bad.Affinity = []berth.Term{{}}
	case 4:
		bad.AntiAffinity = []berth.Term{{}}
	case 5:
		bad.Spread = []berth.Spread{{TopologyKey: "zone", MaxSkew: 0}}
	case 6:
		bad.Spread = []berth.Spread{{TopologyKey: "zone", MaxSkew: 1, MinDomains: -1}}
	case 7:
		bad.Spread = []berth.Spread{{MaxSkew: 1}}
	case 8:
		bad.Gang = "nope"
	}
	node := g.node(g.one([]string{"", "n0", "n1", "q"}))
	if g.percent(30) {
		node.CPU = -1
	} else if g.percent(20) {
		node.Memory = -1
	}
	gang := berth.Gang{Name: g.one([]string{"", "g0", "g1"}), MinMember: g.r.IntN(2), Priority: 1}
	other := g.one([]string{"", "q", "nope"})
	ops := []hvOp{
		{call: "CreatePod", pod: bad},
		{call: "CreatePod", pod: bad},
		{call: "CreatePod", pod: bad},
		{call: "AddNode", node: node},
		{call: "UpdateNode", node: node},
		{call: "RemoveNode", name: other},
		{call: "CreateGang", gang: gang},
		{call: "DeleteGang", name: other},
		{call: "DeletePod", name: other},
		{call: "Advance", ticks: -1},
	}
	return ops[g.r.IntN(len(ops))]
}

func (g *hvGen) nodeOp(m *hvModel) hvOp {
	name := g.one(hvNodeNames)
	k := g.r.IntN(10)
	switch {
	case k < 2:
		return hvOp{call: "AddNode", node: g.node(name), scribble: g.percent(20)}
	case k < 3 && len(m.nodes) > 1:
		return hvOp{call: "RemoveNode", name: m.nodes[g.r.IntN(len(m.nodes))].Name}
	case len(m.nodes) == 0:
		return hvOp{call: "AddNode", node: g.node(name)}
	}
	n := hvCopyNode(m.nodes[g.r.IntN(len(m.nodes))])
	if n.Labels == nil {
		n.Labels = map[string]string{}
	}
	switch g.r.IntN(6) {
	case 0:
		if g.percent(30) {
			delete(n.Labels, "zone")
		} else {
			n.Labels["zone"] = g.zone()
		}
	case 1:
		n.CPU = g.r.IntN(g.p.cpu + 2)
	case 2:
		n.Cordoned = !n.Cordoned
	case 3:
		if len(n.Taints) == 0 {
			n.Taints = []string{"t"}
		} else {
			n.Taints = nil
		}
	case 4:
		if n.Labels["disk"] == "" {
			n.Labels["disk"] = "ssd"
		} else {
			delete(n.Labels, "disk")
		}
	default:
		n = g.node(n.Name)
	}
	return hvOp{call: "UpdateNode", node: n, scribble: g.percent(20)}
}

func (g *hvGen) next(m *hvModel) (hvOp, bool) {
	if len(g.queue) > 0 {
		op := g.queue[0]
		g.queue = g.queue[1:]
		return op, true
	}
	if g.steps >= hvSteps {
		return hvOp{}, false
	}
	g.steps++
	if g.p.early > 0 && g.steps <= g.p.early {
		if op, ok := g.createPod(m); ok {
			op.pod.Priority = 0
			if op.pod.Gang != "" {
				if live := m.gang(op.pod.Gang); live != nil {
					op.pod.Priority = live.spec.Priority
				}
			}
			g.queue = append(g.queue, hvOp{call: "Settle"})
			return op, true
		}
	}
	p := g.p
	weights := []int{p.create, p.del, p.settle, p.advance, p.gangOp, p.nodeOp, p.invalid}
	total := 0
	for _, w := range weights {
		total += w
	}
	kind, x := 0, g.r.IntN(total)
	for x >= weights[kind] {
		x -= weights[kind]
		kind++
	}
	switch kind {
	case 0:
		if op, ok := g.createPod(m); ok {
			return op, true
		}
		fallthrough
	case 1:
		name := g.one(hvPodNames)
		if len(m.pods) > 0 && g.percent(95) {
			name = m.pods[g.r.IntN(len(m.pods))].spec.Name
		}
		return hvOp{call: "DeletePod", name: name}, true
	case 2:
		return hvOp{call: "Settle"}, true
	case 3:
		return hvOp{call: "Advance", ticks: []int{0, 1, 1, 1, 1, 2, 2, 3}[g.r.IntN(8)]}, true
	case 4:
		name := g.one(hvGangNames)
		if g.p.alike {
			name = hvGangNames[0]
		}
		if m.gang(name) == nil {
			if g.templates[name].Labels != nil && m.cov != nil {
				m.cov["gen: gang name used again"]++
			}
			return g.createGang(name), true
		}
		if g.percent(75) {
			// Often the name is taken again at once.
			if g.percent(50) {
				g.queue = append(g.queue, g.createGang(name))
			}
			return hvOp{call: "DeleteGang", name: name}, true
		}
		return g.createGang(name), true
	case 5:
		return g.nodeOp(m), true
	}
	return g.invalid(m), true
}

func hvNewGen(seed uint64, sequence int) *hvGen {
	profile := hvAlikeProfile
	if sequence < hvSequences {
		profile = hvProfiles[sequence%len(hvProfiles)]
	}
	g := &hvGen{
		r:         rand.New(rand.NewPCG(seed, uint64(sequence))),
		p:         profile,
		templates: map[string]berth.Pod{},
		used:      map[string]bool{},
	}
	g.zones = 2 + g.r.IntN(2)
	fewest := 2
	if g.p.alike {
		fewest = 4
	}
	for _, name := range hvNodeNames[:fewest+g.r.IntN(g.p.nodes-fewest+1)] {
		g.queue = append(g.queue, hvOp{call: "AddNode", node: g.node(name), scribble: g.percent(10)})
	}
	for _, name := range hvGangNames[:g.p.gangs] {
		g.queue = append(g.queue, g.createGang(name))
	}
	return g
}

func TestHidden14RandomCallsMatchTheModel(t *testing.T) {
	seed := uint64(1)
	if s := os.Getenv("HIDDEN_SEED"); s != "" {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			t.Fatalf("HIDDEN_SEED: %v", err)
		}
		seed = v
	}
	var cov map[string]int
	if os.Getenv("HV_STATS") == "1" {
		cov = map[string]int{}
	}
	calls := 0
	for i := range hvSequences + hvAlikeSequences {
		g := hvNewGen(seed, i)
		f := hvPlay(func(m *hvModel) (hvOp, bool) {
			op, ok := g.next(m)
			if ok {
				calls++
			}
			return op, ok
		}, cov, 10*time.Second)
		if f == nil {
			continue
		}
		if f.inModel {
			t.Fatalf("seed %d, sequence %d (%s): the model itself failed: %s", seed, i, g.p.name, f.what)
		}
		f = hvShrink(f)
		var b strings.Builder
		b.WriteString("c := berth.New()\n")
		for _, op := range f.ops {
			b.WriteString(op.String() + "\n")
		}
		t.Fatalf("seed %d, sequence %d (%s); shortened to %d calls, the last one differs:\n%s%s",
			seed, i, g.p.name, len(f.ops), b.String(), f.what)
	}
	if cov != nil {
		keys := make([]string, 0, len(cov))
		for k := range cov {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		fmt.Printf("seed %d: %d sequences, %d calls\n", seed, hvSequences+hvAlikeSequences, calls)
		for _, k := range keys {
			fmt.Printf("%9d  %s\n", cov[k], k)
		}
	}
}
