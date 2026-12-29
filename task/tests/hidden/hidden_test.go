// Directed tests. Every expectation is derived by hand from docs/CONTRACT.md;
// the section is named above each case. The same case also runs against the
// model, to catch a mistake in either of the two derivations.
package tests

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"berth"
)

// --- harness ---

type hvH struct {
	s     hvSystem
	prios map[string]int // priority of each gang, for its members
	calls int
}

type hvStop string

type hvCase struct {
	name string
	run  func(*hvH)
}

func hvTry(run func(*hvH), fresh func() hvSystem, limit time.Duration) string {
	done := make(chan string, 1)
	go func() {
		defer func() {
			switch r := recover().(type) {
			case nil:
				done <- ""
			case hvStop:
				done <- string(r)
			default:
				done <- fmt.Sprintf("panic: %v", r)
			}
		}()
		run(&hvH{s: fresh(), prios: map[string]int{}})
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case msg := <-done:
		return msg
	case <-timer.C:
		return "no result within " + limit.String()
	}
}

func hvCluster() hvSystem   { return berth.New() }
func hvReference() hvSystem { return hvNewModel() }

// hvRun runs all cases, each on its own, and reports the failures together.
func hvRun(t *testing.T, cases []hvCase) {
	t.Helper()
	var failed []string
	for _, c := range cases {
		if msg := hvTry(c.run, hvCluster, 10*time.Second); msg != "" {
			failed = append(failed, "- "+c.name+": "+msg)
		}
		if msg := hvTry(c.run, hvReference, 10*time.Second); msg != "" {
			t.Errorf("%s: model disagrees: %s", c.name, msg)
		}
	}
	if len(failed) > 0 {
		t.Errorf("%d of %d cases failed:\n%s", len(failed), len(cases), strings.Join(failed, "\n"))
	}
}

func (h *hvH) failf(format string, args ...any) {
	panic(hvStop(fmt.Sprintf("after call %d: ", h.calls) + fmt.Sprintf(format, args...)))
}

func (h *hvH) err(got, want error) {
	h.calls++
	if got != want {
		h.failf("error %v, want %v", got, want)
	}
}

func (h *hvH) ok(err error) { h.err(err, nil) }

func hvKV(s string) map[string]string {
	m := map[string]string{}
	for _, pair := range strings.Split(s, ",") {
		if pair != "" {
			k, v, _ := strings.Cut(pair, "=")
			m[k] = v
		}
	}
	return m
}

// hvN is a node with plenty of memory and a "host" label holding its name.
func hvN(name string, cpu int, labels string) berth.Node {
	l := hvKV(labels)
	l["host"] = name
	return berth.Node{Name: name, CPU: cpu, Memory: 100, Labels: l}
}

func hvCordoned(n berth.Node) berth.Node { n.Cordoned = true; return n }
func hvTainted(n berth.Node) berth.Node  { n.Taints = []string{"t"}; return n }

func (h *hvH) node(name string, cpu int, labels string) { h.ok(h.s.AddNode(hvN(name, cpu, labels))) }
func (h *hvH) add(n berth.Node)                         { h.ok(h.s.AddNode(n)) }
func (h *hvH) upd(n berth.Node)                         { h.ok(h.s.UpdateNode(n)) }
func (h *hvH) rm(name string)                           { h.ok(h.s.RemoveNode(name)) }
func (h *hvH) del(name string)                          { h.ok(h.s.DeletePod(name)) }
func (h *hvH) delGang(name string)                      { h.ok(h.s.DeleteGang(name)) }
func (h *hvH) adv(ticks int)                            { h.ok(h.s.Advance(ticks)) }

type hvOpt func(*berth.Pod)

func hvL(labels string) hvOpt { return func(p *berth.Pod) { p.Labels = hvKV(labels) } }
func hvPri(n int) hvOpt       { return func(p *berth.Pod) { p.Priority = n } }
func hvGrace(n int) hvOpt     { return func(p *berth.Pod) { p.Grace = n } }
func hvMem(n int) hvOpt       { return func(p *berth.Pod) { p.Memory = n } }
func hvSel(s string) hvOpt    { return func(p *berth.Pod) { p.NodeSelector = hvKV(s) } }
func hvOn1(node string) hvOpt { return hvSel("host=" + node) }
func hvTol(p *berth.Pod)      { p.Tolerations = []string{"t"} }

func hvAff(key, selector string) hvOpt {
	return func(p *berth.Pod) {
		p.Affinity = append(p.Affinity, berth.Term{Selector: hvKV(selector), TopologyKey: key})
	}
}

func hvAnti(key, selector string) hvOpt {
	return func(p *berth.Pod) {
		p.AntiAffinity = append(p.AntiAffinity, berth.Term{Selector: hvKV(selector), TopologyKey: key})
	}
}

func hvSpreadMin(key, selector string, skew, minDomains int) hvOpt {
	return func(p *berth.Pod) {
		p.Spread = append(p.Spread, berth.Spread{Selector: hvKV(selector), TopologyKey: key, MaxSkew: skew, MinDomains: minDomains})
	}
}

func hvSpread(key, selector string, skew int) hvOpt { return hvSpreadMin(key, selector, skew, 0) }

func hvPodOf(name string, cpu int, opts ...hvOpt) berth.Pod {
	p := berth.Pod{Name: name, CPU: cpu}
	for _, o := range opts {
		o(&p)
	}
	return p
}

func (h *hvH) pod(name string, cpu int, opts ...hvOpt) {
	h.ok(h.s.CreatePod(hvPodOf(name, cpu, opts...)))
}

// pods creates several pods that differ only in their names.
func (h *hvH) many(names string, cpu int, opts ...hvOpt) {
	for _, name := range strings.Fields(names) {
		h.pod(name, cpu, opts...)
	}
}

func (h *hvH) gang(name string, minMember, priority int) {
	h.ok(h.s.CreateGang(berth.Gang{Name: name, MinMember: minMember, Priority: priority}))
	h.prios[name] = priority
}

// members creates members of a gang, with its priority.
func (h *hvH) members(gang string, cpu int, names string, opts ...hvOpt) {
	join := func(p *berth.Pod) { p.Gang, p.Priority = gang, h.prios[gang] }
	h.many(names, cpu, append([]hvOpt{join}, opts...)...)
}

// settle expects exactly these events: "+pod:node" bound, "-pod:node" evicted,
// "~pod:node" nominated.
func (h *hvH) settle(want string) {
	h.calls++
	var got []string
	for _, e := range h.s.Settle() {
		sign := map[berth.EventKind]string{berth.Bound: "+", berth.Evicted: "-", berth.Nominated: "~"}[e.Kind]
		got = append(got, sign+e.Pod+":"+e.Node)
	}
	if g := strings.Join(got, " "); g != want {
		h.failf("Settle returned [%s], want [%s]", g, want)
	}
}

// pods lists all pods in order: "a=n1" running, "a=n1*" terminating, "a="
// pending, "a=?n1" pending and nominated.
func (h *hvH) pods(want string) {
	var got []string
	for _, p := range h.s.Pods() {
		s := p.Name + "=" + p.Node
		switch p.Phase {
		case berth.Running:
			if p.Node == "" || p.Nominated != "" {
				s += "<bad running>"
			}
		case berth.Terminating:
			s += "*"
			if p.Node == "" || p.Nominated != "" {
				s += "<bad terminating>"
			}
		case berth.Pending:
			if p.Node != "" {
				s += "<bad pending>"
			}
			if p.Nominated != "" {
				s += "?" + p.Nominated
			}
		default:
			s += "<bad phase>"
		}
		got = append(got, s)
		if one, ok := h.s.Pod(p.Name); !ok || one != p {
			h.failf("Pod(%q) returned %+v %v, Pods has %+v", p.Name, one, ok, p)
		}
	}
	if g := strings.Join(got, " "); g != want {
		h.failf("Pods are [%s], want [%s]", g, want)
	}
}

func (h *hvH) free(want string) {
	var got []string
	for _, n := range h.s.Nodes() {
		got = append(got, fmt.Sprintf("%s=%d", n.Name, n.FreeCPU))
	}
	if g := strings.Join(got, " "); g != want {
		h.failf("free CPU is [%s], want [%s]", g, want)
	}
}

func (h *hvH) gangIs(name string, pending, running int) {
	want := berth.GangInfo{Name: name, Pending: pending, Running: running}
	if got, ok := h.s.Gang(name); !ok || got != want {
		h.failf("Gang(%q) returned %+v %v, want %+v", name, got, ok, want)
	}
}

func (h *hvH) noGang(name string) {
	if got, ok := h.s.Gang(name); ok {
		h.failf("Gang(%q) returned %+v, want none", name, got)
	}
}

// --- 01: counts and minimum ---

// hvS marks a pod as "app=s" and lets it spread over zones among its like.
func hvS(skew int) []hvOpt { return []hvOpt{hvL("app=s"), hvSpread("zone", "app=s", skew)} }

func hvTwoZones(h *hvH) {
	h.node("n1", 20, "zone=a")
	h.node("n2", 6, "zone=b")
}

func TestHidden01SpreadCountsAndMinimum(t *testing.T) {
	hvRun(t, []hvCase{
		// 5: with MaxSkew 1 the pods alternate although n1 always ranks first.
		{"skew one alternates", func(h *hvH) {
			hvTwoZones(h)
			h.many("s1 s2 s3 s4", 1, hvS(1)...)
			h.settle("+s1:n1 +s2:n2 +s3:n1 +s4:n2")
		}},
		// 5: a domain may be MaxSkew above the minimum, not only one.
		{"skew two", func(h *hvH) {
			hvTwoZones(h)
			h.many("s1 s2 s3 s4", 1, hvS(2)...)
			h.settle("+s1:n1 +s2:n1 +s3:n2 +s4:n1")
		}},
		// 5: a domain without matching pods counts 0, even if nothing fits there.
		{"empty domain counts zero", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 0, "zone=b")
			h.many("s1 s2", 1, hvS(1)...)
			h.settle("+s1:n1")
			h.pods("s1=n1 s2=")
		}},
		// 5: with fewer domains than MinDomains the minimum is 0.
		{"fewer domains than MinDomains", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 10, "zone=b")
			h.many("s1 s2 s3", 1, hvL("app=s"), hvSpreadMin("zone", "app=s", 1, 3))
			h.settle("+s1:n1 +s2:n2")
			h.pods("s1=n1 s2=n2 s3=")
		}},
		// 5: a node without the key is in no domain and not eligible.
		{"node without the key is not eligible", func(h *hvH) {
			h.node("n1", 20, "")
			h.node("n2", 5, "zone=a")
			h.pod("s1", 1, hvS(1)...)
			h.settle("+s1:n2")
		}},
		// 1, 5: nor is it an extra domain with a count of 0.
		{"node without the key is no domain", func(h *hvH) {
			h.node("n0", 10, "")
			h.node("n1", 10, "zone=a")
			h.node("n2", 10, "zone=b")
			h.many("s1 s2 s3", 1, hvS(1)...)
			h.settle("+s1:n1 +s2:n2 +s3:n1")
		}},
		// 5: p is counted only if the selector matches it.
		{"selector not matching the pod itself", func(h *hvH) {
			hvTwoZones(h)
			h.pod("t1", 1, hvL("app=t"), hvOn1("n1"))
			h.pod("q", 1, hvL("app=q"), hvSpread("zone", "app=t", 1))
			h.settle("+t1:n1 +q:n1")
		}},
		// 1: an empty selector matches every pod, labelled or not.
		{"empty selector counts every pod", func(h *hvH) {
			hvTwoZones(h)
			h.pod("x", 1, hvOn1("n1"))
			h.pod("y", 1, hvSpread("zone", "", 1))
			h.settle("+x:n1 +y:n2")
		}},
		// 3: every constraint of the pod has to hold.
		{"two constraints together", func(h *hvH) {
			h.node("n1", 20, "zone=a,rack=r1")
			h.node("n2", 15, "zone=a,rack=r2")
			h.node("n3", 10, "zone=b,rack=r1")
			h.node("n4", 5, "zone=b,rack=r2")
			h.pod("x", 1, hvL("app=s"), hvOn1("n1"))
			h.pod("y", 1, hvL("app=s"), hvSpread("zone", "app=s", 1), hvSpread("rack", "app=s", 1))
			h.settle("+x:n1 +y:n4")
		}},
		// 3: no node satisfies both.
		{"two constraints without a common node", func(h *hvH) {
			h.node("n1", 10, "zone=a,rack=r1")
			h.node("n2", 10, "zone=a,rack=r2")
			h.node("n3", 10, "zone=b,rack=r1")
			h.pod("x", 1, hvL("app=s"), hvOn1("n1"))
			h.pod("y", 1, hvL("app=s"), hvSpread("zone", "app=s", 1), hvSpread("rack", "app=s", 1))
			h.settle("+x:n1")
			h.pods("x=n1 y=")
		}},
		// 5: the count is that of the domain, summed over its nodes.
		{"counts are per domain", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 10, "zone=a")
			h.node("n3", 5, "zone=b")
			h.pod("x1", 1, hvL("app=s"), hvOn1("n1"))
			h.pod("x2", 1, hvL("app=s"), hvOn1("n2"))
			h.pod("y", 1, hvS(2)...)
			h.settle("+x1:n1 +x2:n2 +y:n3")
		}},
		// 1: nodes with the same value form a domain; "" is a value.
		{"empty label value is a domain", func(h *hvH) {
			h.node("n1", 20, "zone=")
			h.node("n2", 6, "zone=b")
			h.many("s1 s2 s3", 1, hvS(1)...)
			h.settle("+s1:n1 +s2:n2 +s3:n1")
		}},
	})
}

// --- 02: eligible nodes ---

func TestHidden02SpreadEligibleNodes(t *testing.T) {
	ssd := hvSel("disk=ssd")
	hvRun(t, []hvCase{
		// 5: domains are those with an eligible node; zone c has none.
		{"node selector limits the domains", func(h *hvH) {
			h.node("n1", 10, "zone=a,disk=ssd")
			h.node("n2", 10, "zone=b,disk=ssd")
			h.node("n3", 10, "zone=c")
			h.many("s1 s2 s3", 1, append(hvS(1), ssd)...)
			h.settle("+s1:n1 +s2:n2 +s3:n1")
		}},
		// 5: the count covers the eligible nodes of a domain only.
		{"pods on ineligible nodes are not counted", func(h *hvH) {
			h.node("n1", 10, "zone=a,disk=ssd")
			h.node("n2", 10, "zone=a")
			h.node("n3", 10, "zone=b,disk=ssd")
			h.many("x1 x2", 1, hvL("app=s"), hvOn1("n2"))
			h.pod("y", 1, append(hvS(1), ssd)...)
			h.settle("+x1:n2 +x2:n2 +y:n1")
		}},
		// 5: taints make no difference for eligibility.
		{"tainted node is still a domain", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.add(hvTainted(hvN("n2", 10, "zone=b")))
			h.many("s1 s2", 1, hvS(1)...)
			h.settle("+s1:n1")
			h.pods("s1=n1 s2=")
		}},
		// 5: pods on a tainted node are counted.
		{"pods on a tainted node count", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.add(hvTainted(hvN("n2", 10, "zone=b")))
			h.many("x1 x2", 1, hvL("app=s"), hvOn1("n2"), hvTol)
			h.many("y1 y2 y3 y4", 1, hvS(1)...)
			h.settle("+x1:n2 +x2:n2 +y1:n1 +y2:n1 +y3:n1")
		}},
		// 5: eligibility depends on the pod being placed, not on who is counted.
		{"eligibility is per pod", func(h *hvH) {
			h.node("n1", 10, "zone=a,disk=ssd")
			h.node("n2", 10, "zone=b")
			h.pod("x", 1, hvL("app=s"), hvOn1("n1"))
			h.pod("y", 1, append(hvS(1), ssd)...)
			h.pod("z", 1, hvS(1)...)
			h.settle("+x:n1 +y:n1 +z:n2")
		}},
		// 5: MinDomains is compared with the number of eligible domains.
		{"MinDomains counts eligible domains only", func(h *hvH) {
			h.node("n1", 10, "zone=a,disk=ssd")
			h.node("n2", 10, "zone=b")
			h.node("n3", 10, "zone=c")
			h.many("y1 y2", 1, hvL("app=s"), ssd, hvSpreadMin("zone", "app=s", 1, 2))
			h.settle("+y1:n1")
			h.pods("y1=n1 y2=")
		}},
		// 5: the node has to be eligible.
		{"no eligible node", func(h *hvH) {
			h.node("n1", 10, "")
			h.node("n2", 10, "zone=a")
			h.pod("s", 1, append(hvS(1), hvOn1("n1"))...)
			h.settle("")
		}},
		// 1, 5: all pairs of the node selector have to match.
		{"all pairs of the node selector", func(h *hvH) {
			h.node("n1", 10, "zone=a,disk=ssd,gpu=y")
			h.node("n2", 10, "zone=b,disk=ssd")
			h.many("y1 y2 y3", 1, append(hvS(1), hvSel("disk=ssd,gpu=y"))...)
			h.settle("+y1:n1 +y2:n1 +y3:n1")
		}},
		// 5: a cordoned node is eligible as well, and its pods count.
		{"pods on a cordoned node count", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 10, "zone=b")
			h.many("x1 x2", 1, hvL("app=s"), hvOn1("n2"))
			h.settle("+x1:n2 +x2:n2")
			h.upd(hvCordoned(hvN("n2", 10, "zone=b")))
			h.many("y1 y2 y3 y4", 1, hvS(1)...)
			h.settle("+y1:n1 +y2:n1 +y3:n1")
		}},
	})
}

// --- 03: phases of the counted pods ---

func TestHidden03SpreadAndPodPhases(t *testing.T) {
	hvRun(t, []hvCase{
		// 2: the labels of terminating pods do not count for spread.
		{"terminating pods are not counted", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 5, "zone=b")
			h.many("x1 x2", 1, hvL("app=s"), hvGrace(5), hvOn1("n1"))
			h.settle("+x1:n1 +x2:n1")
			h.del("x1")
			h.del("x2")
			h.pod("y", 1, hvS(1)...)
			h.settle("+y:n1")
			h.pods("x1=n1* x2=n1* y=n1")
		}},
		// 2, 5: nor do they raise the minimum.
		{"terminating pod does not raise the minimum", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 10, "zone=b")
			h.pod("x", 1, hvL("app=s"), hvGrace(5), hvOn1("n2"))
			h.settle("+x:n2")
			h.del("x")
			h.many("y1 y2 y3", 1, hvS(1)...)
			h.settle("+y1:n1 +y2:n2 +y3:n1")
		}},
		// 2: a terminating pod holds its resources all the same.
		{"terminating pod keeps its resources", func(h *hvH) {
			h.node("n1", 2, "zone=a")
			h.node("n2", 10, "zone=b")
			h.pod("x", 2, hvL("app=s"), hvGrace(3), hvOn1("n1"))
			h.settle("+x:n1")
			h.del("x")
			h.many("y1 y2", 1, hvS(1)...)
			h.settle("+y1:n2")
			h.adv(3)
			h.settle("+y2:n1")
		}},
		// 4, 5: an evicted pod stops counting at once, so the evicting pod runs
		// while its victim is still terminating.
		{"victim stops counting at once", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 1, "zone=b")
			h.pod("z", 1, hvPri(5), hvOn1("n2"))
			h.many("v1 v2", 1, hvL("app=s"), hvGrace(3), hvOn1("n1"))
			h.settle("+z:n2 +v1:n1 +v2:n1")
			h.pod("u", 1, append(hvS(2), hvPri(1))...)
			h.settle("-v2:n1 ~u:n1 +u:n1")
			h.pods("z=n2 v1=n1 v2=n1* u=n1")
		}},
		// 4: valid as the cluster is AND with the nominated pod running.
		{"both judgements with a nominated pod", func(h *hvH) {
			h.node("n1", 2, "zone=a")
			h.node("n2", 10, "zone=b")
			h.pod("v", 2, hvGrace(5), hvOn1("n1"))
			h.settle("+v:n1")
			h.pod("u", 2, hvPri(5), hvL("app=s"), hvOn1("n1"))
			h.settle("-v:n1 ~u:n1")
			h.many("y1 y2", 1, hvS(1)...)
			h.settle("+y1:n2")
			h.pods("v=n1* u=?n1 y1=n2 y2=")
			h.adv(5)
			h.settle("+u:n1 +y2:n2")
		}},
		// 4, 5: the nominated pod raises the count of its domain above the skew.
		{"nominated pod counts in its domain", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.add(hvCordoned(hvN("n2", 10, "zone=b")))
			h.pod("v", 1, hvL("app=v"), hvGrace(5), hvOn1("n1"))
			h.settle("+v:n1")
			h.pod("u", 1, hvPri(5), hvL("app=s"), hvOn1("n1"), hvAnti("host", "app=v"))
			h.settle("-v:n1 ~u:n1")
			h.pod("y", 1, hvS(1)...)
			h.settle("")
			h.adv(5)
			h.settle("+u:n1")
			h.upd(hvN("n2", 10, "zone=b"))
			h.settle("+y:n2")
		}},
		// 2, 6: members of a deleted gang are terminating and not counted.
		{"members of a deleted gang are not counted", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 10, "zone=b")
			h.gang("g", 2, 0)
			h.members("g", 0, "m1 m2", hvL("app=s"), hvGrace(5), hvOn1("n1"))
			h.settle("+m1:n1 +m2:n1")
			h.delGang("g")
			h.pod("y", 1, hvS(1)...)
			h.settle("+y:n1")
		}},
	})
}

// --- 04: waiting because of spread ---

// hvWaiting leaves s2 pending: s1 runs on n1 and zone b of n2 is empty.
func hvWaiting(h *hvH, n2 berth.Node, grace int) {
	h.node("n1", 10, "zone=a")
	h.add(n2)
	h.pod("s1", 1, append(hvS(1), hvGrace(grace))...)
	h.pod("s2", 1, hvS(1)...)
	h.settle("+s1:n1")
}

func TestHidden04SpreadWaitersAreReconsidered(t *testing.T) {
	shut := func() berth.Node { return hvCordoned(hvN("n2", 10, "zone=b")) }
	tainted := func() berth.Node { return hvTainted(hvN("n2", 10, "zone=b")) }
	hvRun(t, []hvCase{
		// 4: whatever the reason was why it had to wait, Settle tries again.
		{"a matching pod is bound in the other domain", func(h *hvH) {
			hvWaiting(h, tainted(), 0)
			h.pod("x", 1, hvL("app=s"), hvTol, hvOn1("n2"))
			h.settle("+x:n2 +s2:n1")
		}},
		{"a pod of the same domain starts terminating", func(h *hvH) {
			hvWaiting(h, tainted(), 5)
			h.del("s1")
			h.settle("+s2:n1")
		}},
		{"the node of the empty domain is removed", func(h *hvH) {
			hvWaiting(h, shut(), 0)
			h.rm("n2")
			h.settle("+s2:n1")
		}},
		{"a node with a matching pod is removed", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.add(shut())
			h.node("n3", 10, "zone=a")
			h.pod("s1", 1, append(hvS(1), hvOn1("n3"))...)
			h.pod("s2", 1, hvS(1)...)
			h.settle("+s1:n3")
			h.rm("n3")
			h.settle("+s2:n1")
		}},
		{"the empty domain is uncordoned", func(h *hvH) {
			hvWaiting(h, shut(), 0)
			h.upd(hvN("n2", 10, "zone=b"))
			h.settle("+s2:n2")
		}},
		{"a node loses its topology label", func(h *hvH) {
			hvWaiting(h, shut(), 0)
			h.upd(hvN("n2", 10, ""))
			h.settle("+s2:n1")
		}},
		{"a new node in the empty domain", func(h *hvH) {
			hvWaiting(h, shut(), 0)
			h.node("n3", 10, "zone=b")
			h.settle("+s2:n3")
		}},
		{"a new domain satisfies MinDomains", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 10, "zone=b")
			h.many("s1 s2 s3", 1, hvL("app=s"), hvSpreadMin("zone", "app=s", 1, 3))
			h.settle("+s1:n1 +s2:n2")
			h.node("n3", 10, "zone=c")
			h.settle("+s3:n3")
		}},
		// 5: a third domain that takes nothing keeps the minimum at 0.
		{"an unusable third domain does not help yet", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 10, "zone=b")
			h.many("s1 s2 s3", 1, hvL("app=s"), hvSpreadMin("zone", "app=s", 1, 3))
			h.settle("+s1:n1 +s2:n2")
			h.add(hvCordoned(hvN("n3", 10, "zone=c")))
			h.settle("")
			h.upd(hvN("n3", 10, "zone=c"))
			h.settle("+s3:n3")
		}},
		{"a node stops matching the node selector", func(h *hvH) {
			h.node("n1", 10, "zone=a,disk=ssd")
			h.add(hvCordoned(hvN("n2", 10, "zone=b,disk=ssd")))
			h.many("s1 s2", 1, append(hvS(1), hvSel("disk=ssd"))...)
			h.settle("+s1:n1")
			h.upd(hvCordoned(hvN("n2", 10, "zone=b")))
			h.settle("+s2:n1")
		}},
		{"a terminating pod leaves room in the empty domain", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 1, "zone=b")
			h.pod("x", 1, hvGrace(3), hvOn1("n2"))
			h.many("s1 s2", 1, hvS(1)...)
			h.settle("+x:n2 +s1:n1")
			h.del("x")
			h.settle("")
			h.adv(3)
			h.settle("+s2:n2")
		}},
	})
}

// --- 05: all or nothing ---

func TestHidden05GangAllOrNothing(t *testing.T) {
	hvRun(t, []hvCase{
		// 6: fewer pending members than the need are not a placement.
		{"nothing when the need cannot be met", func(h *hvH) {
			h.node("n1", 2, "")
			h.node("n2", 2, "")
			h.gang("g", 3, 0)
			h.members("g", 2, "m1 m2 m3")
			h.settle("")
			h.pods("m1= m2= m3=")
			h.gangIs("g", 3, 0)
		}},
		// 4: an incomplete gang is not considered.
		{"incomplete gang waits for members", func(h *hvH) {
			h.node("n1", 10, "")
			h.gang("g", 3, 0)
			h.members("g", 1, "m1 m2")
			h.settle("")
			h.members("g", 1, "m3")
			h.settle("+m1:n1 +m2:n1 +m3:n1")
		}},
		{"incomplete gang holds no one back", func(h *hvH) {
			h.node("n1", 2, "")
			h.gang("g", 2, 5)
			h.members("g", 2, "m1")
			h.pod("x", 2)
			h.settle("+x:n1")
		}},
		{"gang that does not fit holds no one back", func(h *hvH) {
			h.node("n1", 10, "")
			h.gang("g", 2, 0)
			h.members("g", 6, "m1 m2")
			h.pod("x", 6)
			h.settle("+x:n1")
		}},
		// 4: for a gang the creation of the gang counts, not that of its members.
		{"queue place is the creation of the gang", func(h *hvH) {
			h.node("n1", 2, "")
			h.gang("g", 1, 0)
			h.pod("x", 2)
			h.members("g", 2, "m")
			h.settle("+m:n1")
		}},
		{"priority before age", func(h *hvH) {
			h.node("n1", 2, "")
			h.pod("x", 2)
			h.gang("g", 1, 1)
			h.members("g", 2, "m")
			h.settle("+m:n1")
		}},
		{"late members keep the turn of the gang", func(h *hvH) {
			h.node("n1", 4, "")
			h.gang("g", 2, 0)
			h.members("g", 2, "m1")
			h.pod("x", 2)
			h.members("g", 2, "m2")
			h.settle("+m1:n1 +m2:n1")
		}},
		// 4, 6: running members count for completeness and lower the need.
		{"one more member for a running gang", func(h *hvH) {
			h.node("n1", 10, "")
			h.gang("g", 2, 0)
			h.members("g", 1, "m1 m2")
			h.settle("+m1:n1 +m2:n1")
			h.members("g", 1, "m3")
			h.settle("+m3:n1")
			h.gangIs("g", 0, 3)
		}},
		{"gang that lost members is incomplete again", func(h *hvH) {
			h.node("n1", 6, "")
			h.gang("g", 3, 0)
			h.members("g", 2, "m1 m2 m3")
			h.settle("+m1:n1 +m2:n1 +m3:n1")
			h.members("g", 2, "m4")
			h.settle("")
			h.del("m1")
			h.del("m2")
			h.settle("")
			h.members("g", 2, "m5")
			h.settle("+m4:n1 +m5:n1")
		}},
		{"a refill below the need places nothing", func(h *hvH) {
			h.node("n1", 6, "")
			h.gang("g", 3, 0)
			h.members("g", 2, "m1 m2 m3")
			h.settle("+m1:n1 +m2:n1 +m3:n1")
			h.del("m1")
			h.del("m2")
			h.members("g", 3, "m4 m5")
			h.settle("")
			h.gangIs("g", 2, 1)
		}},
		// 6: a terminating pod is no longer a member.
		{"terminating member is no member", func(h *hvH) {
			h.node("n1", 10, "")
			h.gang("g", 2, 0)
			h.members("g", 1, "m1 m2", hvGrace(5))
			h.settle("+m1:n1 +m2:n1")
			h.del("m1")
			h.gangIs("g", 0, 1)
			h.members("g", 1, "m3")
			h.settle("+m3:n1")
			h.gangIs("g", 0, 2)
		}},
	})
}

// --- 06: rules judged for the members together ---

func TestHidden06GangJointRules(t *testing.T) {
	g := hvL("app=g")
	company := hvAff("zone", "app=g")
	even := hvSpread("zone", "app=g", 1)
	hvRun(t, []hvCase{
		// 3: judged with all pods of the placement running.
		{"mutual affinity", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.gang("g", 2, 0)
			h.members("g", 1, "m1", hvL("app=a"), hvAff("zone", "app=b"))
			h.members("g", 1, "m2", hvL("app=b"), hvAff("zone", "app=a"))
			h.settle("+m1:n1 +m2:n1")
		}},
		{"affinity to a later member", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 5, "zone=b")
			h.gang("g", 2, 0)
			h.members("g", 1, "m1", hvAff("zone", "app=b"))
			h.members("g", 1, "m2", hvL("app=b"), hvOn1("n2"))
			h.settle("+m1:n2 +m2:n2")
		}},
		// 3 rule 3: each member needs company in its zone; n1 has room for two
		// only, and one alone on n2 would not do.
		{"self affinity needs one domain", func(h *hvH) {
			n1 := hvN("n1", 10, "zone=a")
			n1.Memory = 2
			h.add(n1)
			h.node("n2", 8, "zone=b")
			h.gang("g", 3, 0)
			h.members("g", 1, "m1 m2 m3", g, company, hvMem(1))
			h.settle("+m1:n2 +m2:n2 +m3:n2")
		}},
		{"self affinity allows two domains with company", func(h *hvH) {
			h.node("n1", 4, "zone=a")
			h.node("n2", 4, "zone=b")
			h.gang("g", 4, 0)
			h.members("g", 2, "m1 m2 m3 m4", g, company)
			h.settle("+m1:n1 +m2:n1 +m3:n2 +m4:n2")
		}},
		// 3 rule 3: an older match is out of reach, the members match each other.
		{"members keep each other company", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n3", 1, "zone=c")
			h.pod("x", 1, g, hvOn1("n3"))
			h.settle("+x:n3")
			h.gang("g", 2, 0)
			h.members("g", 1, "m1 m2", g, company)
			h.settle("+m1:n1 +m2:n1")
		}},
		// 3 rule 4: first fit would put m1 where m2 has to be.
		{"anti-affinity needs the first member to yield", func(h *hvH) {
			h.node("n1", 10, "")
			h.node("n2", 5, "")
			h.gang("g", 2, 0)
			h.members("g", 1, "m1", g)
			h.members("g", 1, "m2", hvOn1("n1"), hvAnti("host", "app=g"))
			h.settle("+m1:n2 +m2:n1")
		}},
		// 6: resources alone can defeat first fit.
		{"first fit fails but an assignment exists", func(h *hvH) {
			h.node("n1", 10, "")
			h.node("n2", 8, "")
			h.gang("g", 2, 0)
			h.members("g", 2, "m1")
			h.members("g", 9, "m2")
			h.settle("+m1:n2 +m2:n1")
		}},
		// 5: spread is judged on the final state, so m1 and m2 share a node.
		{"spread on the final state", func(h *hvH) {
			h.node("n1", 20, "zone=a")
			h.node("n2", 10, "zone=b")
			h.gang("g", 4, 0)
			h.members("g", 1, "m1 m2 m3 m4", g, even)
			h.settle("+m1:n1 +m2:n1 +m3:n2 +m4:n2")
		}},
		{"a small domain limits the large one", func(h *hvH) {
			h.node("n1", 20, "zone=a")
			h.node("n2", 1, "zone=b")
			h.gang("g", 3, 0)
			h.members("g", 1, "m1 m2 m3 m4", g, even)
			h.settle("+m1:n1 +m2:n1 +m3:n2")
			h.pods("m1=n1 m2=n1 m3=n2 m4=")
		}},
		// 3: only the constraints of the pod being judged count.
		{"spread of one member only", func(h *hvH) {
			h.node("n1", 20, "zone=a")
			h.node("n2", 10, "zone=b")
			h.gang("g", 3, 0)
			h.members("g", 1, "m1", g, even)
			h.members("g", 1, "m2 m3", g, hvOn1("n1"))
			h.settle("+m1:n2 +m2:n1 +m3:n1")
		}},
		// 3 rule 4: rules of running pods apply to the members.
		{"anti-affinity of a running pod", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 10, "zone=b")
			h.pod("x", 1, hvAnti("zone", "app=g"), hvOn1("n1"))
			h.settle("+x:n1")
			h.gang("g", 2, 0)
			h.members("g", 1, "m1 m2", g)
			h.settle("+m1:n2 +m2:n2")
		}},
		// 6: the placement need not hold every pending member.
		{"a member that can never be placed is left out", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.gang("g", 1, 0)
			h.members("g", 1, "m1", hvAff("zone", "app=nobody"))
			h.members("g", 1, "m2")
			h.settle("+m2:n1")
			h.pods("m1= m2=n1")
		}},
	})
}

// --- 07: which placement ---

func TestHidden07GangChoice(t *testing.T) {
	hvRun(t, []hvCase{
		// 6: the most members.
		{"more members beat an older member", func(h *hvH) {
			h.node("n1", 6, "")
			h.gang("g", 1, 0)
			h.members("g", 6, "m1")
			h.members("g", 3, "m2 m3")
			h.settle("+m2:n1 +m3:n1")
		}},
		// 6: the first member for which two placements differ decides.
		{"first member takes the best node", func(h *hvH) {
			h.node("n1", 10, "")
			h.node("n2", 6, "")
			h.node("n3", 6, "")
			h.gang("g", 3, 0)
			h.members("g", 6, "m1")
			h.members("g", 5, "m2 m3")
			h.settle("+m1:n1 +m2:n2 +m3:n3")
		}},
		// 4: the ranking is made once, before anything is placed.
		{"ranks are not recomputed", func(h *hvH) {
			h.node("n1", 10, "")
			h.node("n2", 9, "")
			h.gang("g", 2, 0)
			h.members("g", 4, "m1 m2")
			h.settle("+m1:n1 +m2:n1")
		}},
		// 4: free CPU, not capacity.
		{"rank by free CPU", func(h *hvH) {
			h.node("n1", 10, "")
			h.node("n2", 8, "")
			h.pod("x", 5, hvOn1("n1"))
			h.gang("g", 2, 0)
			h.members("g", 1, "m1 m2")
			h.settle("+x:n1 +m1:n2 +m2:n2")
		}},
		{"extra members fill the room", func(h *hvH) {
			h.node("n1", 4, "")
			h.node("n2", 4, "")
			h.gang("g", 2, 0)
			h.members("g", 2, "m1 m2 m3 m4 m5")
			h.settle("+m1:n1 +m2:n1 +m3:n2 +m4:n2")
			h.gangIs("g", 1, 4)
		}},
		{"a middle member is left out", func(h *hvH) {
			h.node("n1", 4, "")
			h.gang("g", 1, 0)
			h.members("g", 2, "m1")
			h.members("g", 4, "m2")
			h.members("g", 2, "m3")
			h.settle("+m1:n1 +m3:n1")
		}},
		// 6: any node comes before staying pending, for the older member.
		{"older member is preferred among equals", func(h *hvH) {
			h.node("n1", 11, "")
			h.gang("g", 1, 0)
			h.members("g", 1, "m1")
			h.members("g", 10, "m2 m3")
			h.settle("+m1:n1 +m2:n1")
		}},
		// 6: order of creation, not of names.
		{"member order is creation order", func(h *hvH) {
			h.node("n1", 2, "")
			h.gang("g", 1, 0)
			h.members("g", 2, "z a")
			h.settle("+z:n1")
		}},
		{"a member made again goes last", func(h *hvH) {
			h.gang("g", 1, 0)
			h.members("g", 2, "m1 m2")
			h.del("m1")
			h.members("g", 2, "m1")
			h.node("n1", 2, "")
			h.settle("+m2:n1")
		}},
		// 6: the need is at least 1.
		{"rest of a running gang as room appears", func(h *hvH) {
			h.node("n1", 2, "")
			h.gang("g", 1, 0)
			h.members("g", 2, "m1 m2 m3")
			h.settle("+m1:n1")
			h.node("n2", 4, "")
			h.settle("+m2:n2 +m3:n2")
		}},
		// 4: equal free CPU is decided by name; memory plays no part.
		{"ties by name and memory ignored", func(h *hvH) {
			small := hvN("na", 10, "")
			small.Memory = 3
			h.node("nb", 10, "")
			h.add(small)
			h.gang("g", 2, 0)
			h.members("g", 1, "m1 m2", hvMem(1))
			h.settle("+m1:na +m2:na")
		}},
	})
}

// --- 08: a gang makes room ---

// hvThree fills n1 (6 CPU) with v1, v2, v3 of 2 CPU each.
func hvThree(h *hvH, g2, g3 int) {
	h.node("n1", 6, "")
	h.pod("v1", 2, hvGrace(g2))
	h.pod("v2", 2, hvGrace(g2))
	h.pod("v3", 2, hvGrace(g3))
	h.settle("+v1:n1 +v2:n1 +v3:n1")
	h.gang("g", 2, 1)
	h.members("g", 2, "m1 m2")
}

func TestHidden08GangEviction(t *testing.T) {
	g := hvL("app=g")
	hvRun(t, []hvCase{
		// 4: blocks are put back oldest first; the rest are the victims.
		{"evicts only what is needed", func(h *hvH) {
			hvThree(h, 0, 0)
			h.settle("-v2:n1 -v3:n1 ~m1:n1 ~m2:n1 +m1:n1 +m2:n1")
			h.pods("v1=n1 m1=n1 m2=n1")
		}},
		{"waits under its nomination", func(h *hvH) {
			hvThree(h, 2, 2)
			h.settle("-v2:n1 -v3:n1 ~m1:n1 ~m2:n1")
			h.pods("v1=n1 v2=n1* v3=n1* m1=?n1 m2=?n1")
			h.free("n1=0")
			h.adv(1)
			h.settle("")
			h.adv(1)
			h.settle("+m1:n1 +m2:n1")
		}},
		{"one victim gone is not enough", func(h *hvH) {
			hvThree(h, 0, 3)
			h.settle("-v2:n1 -v3:n1 ~m1:n1 ~m2:n1")
			h.pods("v1=n1 v3=n1* m1=?n1 m2=?n1")
			h.adv(2)
			h.settle("")
			h.adv(1)
			h.settle("+m1:n1 +m2:n1")
		}},
		// 4: highest priority is put back first, whatever its age.
		{"higher priority is spared", func(h *hvH) {
			h.node("n1", 4, "")
			h.pod("v1", 2)
			h.pod("v2", 2, hvPri(2))
			h.settle("+v2:n1 +v1:n1")
			h.gang("g", 1, 3)
			h.members("g", 2, "m1")
			h.settle("-v1:n1 ~m1:n1 +m1:n1")
		}},
		// 4: nothing is evicted if even that would not help.
		{"hopeless gang evicts nothing", func(h *hvH) {
			h.node("n1", 6, "")
			h.pod("w", 4, hvPri(9))
			h.pod("v", 2)
			h.settle("+w:n1 +v:n1")
			h.gang("g", 2, 1)
			h.members("g", 2, "m1 m2")
			h.settle("")
			h.pods("w=n1 v=n1 m1= m2=")
		}},
		// 6: a gang evicts only while fewer than MinMember members run.
		{"a running gang does not evict", func(h *hvH) {
			h.node("n1", 4, "")
			h.gang("g", 1, 1)
			h.members("g", 2, "m1")
			h.pod("v", 2)
			h.settle("+m1:n1 +v:n1")
			h.members("g", 2, "m2")
			h.settle("")
		}},
		{"a gang short of members evicts for the need", func(h *hvH) {
			h.node("n1", 4, "")
			h.gang("g", 2, 1)
			h.members("g", 2, "m1 m2")
			h.settle("+m1:n1 +m2:n1")
			h.del("m2")
			h.pod("v", 2)
			h.settle("+v:n1")
			h.members("g", 2, "m3")
			h.settle("-v:n1 ~m3:n1 +m3:n1")
		}},
		// 6: the nomination is chosen like any placement: most members.
		{"nomination takes as many members as fit", func(h *hvH) {
			h.node("n1", 6, "")
			h.pod("v", 6)
			h.settle("+v:n1")
			h.gang("g", 2, 1)
			h.members("g", 2, "m1 m2 m3")
			h.settle("-v:n1 ~m1:n1 ~m2:n1 ~m3:n1 +m1:n1 +m2:n1 +m3:n1")
		}},
		// 4: ranks are those of the cluster without the victims.
		{"nomination ranks without the victims", func(h *hvH) {
			h.node("n1", 10, "")
			h.node("n2", 8, "")
			h.pod("v", 9, hvOn1("n1"), hvGrace(3))
			h.pod("y", 2, hvOn1("n2"), hvPri(9))
			h.settle("+y:n2 +v:n1")
			h.gang("g", 2, 1)
			h.members("g", 2, "m1")
			h.members("g", 7, "m2")
			h.settle("-v:n1 ~m1:n1 ~m2:n1")
		}},
		// 4: the older pod in the way is put back, the gang goes to the other node.
		{"only one of two blockers goes", func(h *hvH) {
			h.node("n1", 10, "")
			h.node("n2", 10, "")
			h.pod("v1", 1, hvL("app=z"), hvOn1("n1"))
			h.pod("v2", 1, hvL("app=z"), hvOn1("n2"))
			h.settle("+v1:n1 +v2:n2")
			h.gang("g", 2, 1)
			h.members("g", 1, "m1 m2", hvAnti("host", "app=z"))
			h.settle("-v2:n2 ~m1:n2 ~m2:n2 +m1:n2 +m2:n2")
		}},
		{"one member per node needs both victims", func(h *hvH) {
			h.node("n1", 10, "")
			h.node("n2", 10, "")
			h.pod("v1", 1, hvL("app=z"), hvOn1("n1"))
			h.pod("v2", 1, hvL("app=z"), hvOn1("n2"))
			h.settle("+v1:n1 +v2:n2")
			h.gang("g", 2, 1)
			h.members("g", 1, "m1 m2", g, hvAnti("host", "app=z"), hvAnti("host", "app=g"))
			h.settle("-v1:n1 -v2:n2 ~m1:n1 ~m2:n2 +m1:n1 +m2:n2")
		}},
		// 4 point 1: with all blocks gone the affinity target is gone too, so
		// nothing is evicted, although evicting w alone would have worked.
		{"affinity target among the candidates", func(h *hvH) {
			h.node("n1", 4, "")
			h.pod("t", 1, hvL("app=t"))
			h.pod("w", 3)
			h.settle("+t:n1 +w:n1")
			h.gang("g", 1, 1)
			h.members("g", 2, "m", hvAff("host", "app=t"))
			h.settle("")
			h.pods("t=n1 w=n1 m=")
		}},
	})
}

// --- 09: gangs as victims ---

// hvLow fills n1 with a running gang "low" of MinMember 2 and priority 0.
func hvLow(h *hvH, capacity int, names, bound string, opts ...hvOpt) {
	h.node("n1", capacity, "")
	h.gang("low", 2, 0)
	h.members("low", 1, names, opts...)
	h.settle(bound)
}

func hvFour(h *hvH) { hvLow(h, 4, "a b c d", "+a:n1 +b:n1 +c:n1 +d:n1") }

func TestHidden09GangsAsVictims(t *testing.T) {
	hvRun(t, []hvCase{
		// 6: the MinMember oldest are the core, every other is its own block.
		{"youngest surplus goes first", func(h *hvH) {
			hvFour(h)
			h.pod("u", 1, hvPri(1))
			h.settle("-d:n1 ~u:n1 +u:n1")
			h.gangIs("low", 0, 3)
		}},
		{"two surplus members", func(h *hvH) {
			hvFour(h)
			h.pod("u", 2, hvPri(1))
			h.settle("-c:n1 -d:n1 ~u:n1 +u:n1")
			h.gangIs("low", 0, 2)
		}},
		// 6: surplus members can only be put back after their core.
		{"core out takes the surplus along", func(h *hvH) {
			hvFour(h)
			h.pod("u", 3, hvPri(1))
			h.settle("-a:n1 -b:n1 -c:n1 -d:n1 ~u:n1 +u:n1")
			h.gangIs("low", 0, 0)
			h.free("n1=1")
		}},
		// 6: oldest means created first, not bound first.
		{"core is by creation", func(h *hvH) {
			h.node("n1", 2, "")
			h.gang("low", 2, 0)
			h.members("low", 1, "a", hvOn1("n2"))
			h.members("low", 1, "b c")
			h.settle("+b:n1 +c:n1")
			h.node("n2", 1, "")
			h.settle("+a:n2")
			h.pod("u", 1, hvPri(1), hvOn1("n1"))
			h.settle("-c:n1 ~u:n1 +u:n1")
		}},
		{"fewer than MinMember are all core", func(h *hvH) {
			h.node("n1", 3, "")
			h.gang("low", 3, 0)
			h.members("low", 1, "a b c")
			h.settle("+a:n1 +b:n1 +c:n1")
			h.del("a")
			h.pod("u", 2, hvPri(1))
			h.settle("-b:n1 -c:n1 ~u:n1 +u:n1")
		}},
		{"next oldest moves into the core", func(h *hvH) {
			hvFour(h)
			h.del("a")
			h.pod("u", 2, hvPri(1))
			h.settle("-d:n1 ~u:n1 +u:n1")
		}},
		// 4: among equal priority the block with the oldest pod is put back first.
		{"older single pod is spared before a core", func(h *hvH) {
			h.node("n1", 3, "")
			h.pod("s", 1)
			h.gang("low", 2, 0)
			h.members("low", 1, "a b")
			h.settle("+s:n1 +a:n1 +b:n1")
			h.pod("u", 1, hvPri(1))
			h.settle("-a:n1 -b:n1 ~u:n1 +u:n1")
		}},
		{"surplus is ordered by its own age", func(h *hvH) {
			h.node("n1", 3, "")
			h.gang("low", 1, 0)
			h.members("low", 1, "a")
			h.pod("s", 1)
			h.members("low", 1, "b")
			h.settle("+a:n1 +b:n1 +s:n1")
			h.pod("u", 1, hvPri(1))
			h.settle("-b:n1 ~u:n1 +u:n1")
		}},
		{"priority before age among blocks", func(h *hvH) {
			h.node("n1", 3, "")
			h.gang("low", 2, 0)
			h.members("low", 1, "a b")
			h.pod("s", 1, hvPri(1))
			h.settle("+s:n1 +a:n1 +b:n1")
			h.pod("u", 1, hvPri(2))
			h.settle("-a:n1 -b:n1 ~u:n1 +u:n1")
		}},
		// 4: a gang that lost its core is incomplete and not considered.
		{"gang without its core is incomplete", func(h *hvH) {
			hvLow(h, 2, "a b c", "+a:n1 +b:n1")
			h.pod("u", 2, hvPri(1))
			h.settle("-a:n1 -b:n1 ~u:n1 +u:n1")
			h.gangIs("low", 1, 0)
			h.del("u")
			h.settle("")
			h.members("low", 1, "d")
			h.settle("+c:n1 +d:n1")
		}},
		// 4, 6: cores are ordered by their oldest pod, not by gang creation.
		{"age of a block is that of its oldest pod", func(h *hvH) {
			h.node("n1", 2, "")
			h.gang("g1", 1, 0)
			h.gang("g2", 1, 0)
			h.members("g2", 1, "x")
			h.members("g1", 1, "y")
			h.settle("+y:n1 +x:n1")
			h.pod("u", 1, hvPri(1))
			h.settle("-y:n1 ~u:n1 +u:n1")
		}},
		{"evicted members leave the gang at once", func(h *hvH) {
			hvLow(h, 2, "a b", "+a:n1 +b:n1", hvGrace(5))
			h.pod("u", 2, hvPri(1))
			h.settle("-a:n1 -b:n1 ~u:n1")
			h.gangIs("low", 0, 0)
			h.pods("a=n1* b=n1* u=?n1")
			h.adv(5)
			h.settle("+u:n1")
		}},
		{"a gang takes the surplus of another", func(h *hvH) {
			hvFour(h)
			h.gang("high", 2, 1)
			h.members("high", 1, "h1 h2")
			h.settle("-c:n1 -d:n1 ~h1:n1 ~h2:n1 +h1:n1 +h2:n1")
		}},
	})
}

// --- 10: nominations ---

// hvNom nominates u (priority 5) on n1, where v (2 of 4 CPU) is still
// terminating.
func hvNom(h *hvH, grace int) {
	h.node("n1", 4, "")
	h.pod("v", 2, hvGrace(grace))
	h.settle("+v:n1")
	h.pod("u", 4, hvPri(5))
	h.settle("-v:n1 ~u:n1")
}

// hvNomGang nominates the members of gang g on n1 in place of v.
func hvNomGang(h *hvH, capacity, cpu int, names, events string) {
	h.node("n1", capacity, "")
	h.pod("v", capacity, hvGrace(5))
	h.settle("+v:n1")
	h.gang("g", 2, 5)
	h.members("g", cpu, names)
	h.settle(events)
}

func TestHidden10Nominations(t *testing.T) {
	hvRun(t, []hvCase{
		// 4: the room is reserved against units behind.
		{"reserves room against units behind", func(h *hvH) {
			hvNom(h, 3)
			h.pod("y", 2, hvPri(1))
			h.settle("")
			h.pods("v=n1* u=?n1 y=")
			h.free("n1=2")
			h.adv(3)
			h.settle("+u:n1")
		}},
		// 4: but not against units ahead; with the victims gone and no room
		// left the nomination then ends.
		{"does not reserve against units ahead", func(h *hvH) {
			hvNom(h, 3)
			h.pod("y", 2, hvPri(9))
			h.settle("+y:n1")
			h.pods("v=n1* u=?n1 y=n1")
			h.adv(3)
			h.settle("")
			h.pods("u= y=n1")
		}},
		{"an older unit of equal priority is ahead", func(h *hvH) {
			h.node("n1", 4, "")
			h.pod("v", 2, hvGrace(3))
			h.settle("+v:n1")
			h.pod("y", 2, hvPri(5), hvSel("disk=ssd"))
			h.pod("u", 4, hvPri(5))
			h.settle("-v:n1 ~u:n1")
			h.upd(hvN("n1", 4, "disk=ssd"))
			h.settle("+y:n1")
		}},
		{"a younger unit of equal priority is behind", func(h *hvH) {
			hvNom(h, 3)
			h.pod("y", 2, hvPri(5))
			h.settle("")
		}},
		// 4: valid as the cluster is as well, a nominated pod enables nothing.
		{"a nominated pod is no affinity target", func(h *hvH) {
			h.node("n1", 6, "")
			h.pod("v", 4, hvGrace(3))
			h.settle("+v:n1")
			h.pod("u", 3, hvPri(5), hvL("app=t"))
			h.settle("-v:n1 ~u:n1")
			h.pod("y", 1, hvPri(1), hvAff("host", "app=t"))
			h.settle("")
			h.adv(3)
			h.settle("+u:n1 +y:n1")
		}},
		// 3, 4: with u running in zone a, y is not the first of its kind.
		{"nominated pod ends the self affinity escape", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 10, "zone=b")
			h.pod("v", 1, hvL("app=v"), hvGrace(3), hvOn1("n1"))
			h.settle("+v:n1")
			h.pod("u", 1, hvPri(5), hvL("app=t"), hvOn1("n1"), hvAnti("host", "app=v"))
			h.settle("-v:n1 ~u:n1")
			h.pod("y", 1, hvL("app=t"), hvAff("zone", "app=t"))
			h.settle("+y:n1")
		}},
		{"anti-affinity of a nominated pod repels", func(h *hvH) {
			h.node("n1", 20, "")
			h.node("n2", 5, "")
			h.pod("v", 1, hvL("app=v"), hvGrace(3), hvOn1("n1"))
			h.settle("+v:n1")
			h.pod("u", 1, hvPri(5), hvOn1("n1"), hvAnti("host", "app=v"), hvAnti("host", "app=y"))
			h.settle("-v:n1 ~u:n1")
			h.pod("y", 1, hvL("app=y"))
			h.settle("+y:n2")
		}},
		// 4: ranks are not affected by nominations.
		{"ranks ignore nominations", func(h *hvH) {
			h.node("n1", 10, "")
			h.node("n2", 6, "")
			h.pod("v", 2, hvL("app=v"), hvGrace(3), hvOn1("n1"))
			h.settle("+v:n1")
			h.pod("u", 5, hvPri(5), hvOn1("n1"), hvAnti("host", "app=v"))
			h.settle("-v:n1 ~u:n1")
			h.pod("y", 1)
			h.settle("+y:n1")
		}},
		// 4, 6: every nominated member reserves its room, on every node.
		{"all members reserve their room", func(h *hvH) {
			h.node("n1", 4, "")
			h.node("n2", 4, "")
			h.many("low1 low2", 4, hvPri(1), hvGrace(5))
			h.settle("+low1:n1 +low2:n2")
			h.gang("g", 2, 9)
			h.members("g", 3, "m1 m2")
			h.settle("-low1:n1 -low2:n2 ~m1:n1 ~m2:n2")
			h.pod("z", 0)
			h.settle("")
			h.adv(5)
			h.settle("+m1:n1 +m2:n2 +z:n1")
		}},
		// 4: losing a running member makes the gang incomplete, although no
		// nominated pod is touched.
		{"ends when a running member is lost", func(h *hvH) {
			h.node("n1", 4, "")
			h.gang("g", 2, 9)
			h.members("g", 1, "r s")
			h.settle("+r:n1 +s:n1")
			h.del("s")
			h.pod("low", 3, hvPri(1), hvGrace(5))
			h.settle("+low:n1")
			h.members("g", 3, "m")
			h.settle("-low:n1 ~m:n1")
			h.del("r")
			h.pods("low=n1* m=")
			h.adv(5)
			h.pod("y", 4)
			h.settle("+y:n1")
		}},
		// 4: ends when its unit is placed, also elsewhere.
		{"ends when placed elsewhere", func(h *hvH) {
			h.node("n1", 4, "")
			h.pod("v", 4, hvGrace(5))
			h.settle("+v:n1")
			h.pod("u", 4, hvPri(5))
			h.settle("-v:n1 ~u:n1")
			h.node("n2", 4, "")
			h.settle("+u:n2")
			h.pods("v=n1* u=n2")
			h.adv(5)
			h.pod("y", 4)
			h.settle("+y:n1")
		}},
		{"ends when the pod is deleted", func(h *hvH) {
			hvNom(h, 5)
			h.pod("y", 2)
			h.settle("")
			h.del("u")
			h.settle("+y:n1")
		}},
		{"ends when the node is removed", func(h *hvH) {
			hvNom(h, 5)
			h.rm("n1")
			h.pods("u=")
		}},
		// 4: UpdateNode does not end a nomination.
		{"survives a cordon", func(h *hvH) {
			hvNom(h, 3)
			h.upd(hvCordoned(hvN("n1", 4, "")))
			h.pods("v=n1* u=?n1")
			h.settle("")
			h.pods("v=n1* u=?n1")
			h.upd(hvN("n1", 4, ""))
			h.adv(3)
			h.settle("+u:n1")
		}},
		{"ends when the victims are gone and there is no room", func(h *hvH) {
			hvNom(h, 3)
			h.upd(hvCordoned(hvN("n1", 4, "")))
			h.adv(3)
			h.pods("u=?n1")
			h.settle("")
			h.pods("u=")
		}},
		{"after it ends the unit evicts anew", func(h *hvH) {
			h.node("n1", 4, "")
			h.node("n2", 4, "")
			h.pod("w", 4, hvOn1("n2"))
			h.pod("v", 4, hvOn1("n1"), hvGrace(3))
			h.settle("+w:n2 +v:n1")
			h.pod("u", 4, hvPri(5))
			h.settle("-v:n1 ~u:n1")
			h.upd(hvCordoned(hvN("n1", 4, "")))
			h.adv(3)
			h.settle("-w:n2 ~u:n2 +u:n2")
		}},
		// 4 step 2: nothing happens while victims remain, although w could go.
		{"no second eviction while victims remain", func(h *hvH) {
			h.node("n1", 4, "")
			h.node("n2", 4, "")
			h.pod("w", 4, hvOn1("n2"))
			h.pod("v", 4, hvOn1("n1"), hvGrace(5))
			h.settle("+w:n2 +v:n1")
			h.pod("u", 4, hvPri(5))
			h.settle("-v:n1 ~u:n1")
			h.settle("")
			h.pods("w=n2 v=n1* u=?n1")
			h.adv(5)
			h.settle("+u:n1")
		}},
		// 2: a gone pod never comes back, the new v is another pod.
		{"victims are pods, not names", func(h *hvH) {
			h.node("n1", 4, "")
			h.pod("v", 4, hvGrace(3))
			h.settle("+v:n1")
			h.pod("u", 4, hvPri(5))
			h.settle("-v:n1 ~u:n1")
			h.adv(3)
			h.pod("v", 4, hvPri(9))
			h.settle("+v:n1")
			h.pods("u= v=n1")
		}},
		{"an incomplete gang loses it", func(h *hvH) {
			hvNomGang(h, 4, 2, "m1 m2", "-v:n1 ~m1:n1 ~m2:n1")
			h.del("m2")
			h.pods("v=n1* m1=")
		}},
		// 4: removing one nominated pod ends it for all.
		{"deleting one member ends it for all", func(h *hvH) {
			hvNomGang(h, 3, 1, "m1 m2 m3", "-v:n1 ~m1:n1 ~m2:n1 ~m3:n1")
			h.del("m3")
			h.pods("v=n1* m1= m2=")
			h.settle("")
			h.adv(5)
			h.settle("+m1:n1 +m2:n1")
		}},
		{"placing part of it ends it for all", func(h *hvH) {
			hvNomGang(h, 3, 1, "m1 m2 m3", "-v:n1 ~m1:n1 ~m2:n1 ~m3:n1")
			h.node("n2", 2, "")
			h.settle("+m1:n2 +m2:n2")
			h.pods("v=n1* m1=n2 m2=n2 m3=")
		}},
		{"a new member is not nominated", func(h *hvH) {
			hvNomGang(h, 4, 2, "m1 m2", "-v:n1 ~m1:n1 ~m2:n1")
			h.members("g", 2, "m3")
			h.settle("")
			h.pods("v=n1* m1=?n1 m2=?n1 m3=")
			h.adv(5)
			h.settle("+m1:n1 +m2:n1")
		}},
		// 4: a placement is looked for with the nominations ahead, also when
		// evicting.
		{"a nomination ahead bars a second evictor", func(h *hvH) {
			h.node("n1", 6, "")
			h.many("v1 v2", 3, hvGrace(3))
			h.settle("+v1:n1 +v2:n1")
			h.many("u1 u2", 3, hvPri(5))
			h.settle("-v2:n1 ~u1:n1")
			h.pods("v1=n1 v2=n1* u1=?n1 u2=")
			h.adv(3)
			h.settle("+u1:n1 -v1:n1 ~u2:n1")
			h.adv(3)
			h.settle("+u2:n1")
		}},
	})
}

// --- 11: the life of a gang ---

func TestHidden11GangLifecycle(t *testing.T) {
	gang := func(name string, minMember int) berth.Gang { return berth.Gang{Name: name, MinMember: minMember} }
	hvRun(t, []hvCase{
		// 1: errors and their order.
		{"CreateGang errors", func(h *hvH) {
			h.err(h.s.CreateGang(gang("", 1)), berth.ErrInvalid)
			h.err(h.s.CreateGang(gang("g", 0)), berth.ErrInvalid)
			h.err(h.s.CreateGang(gang("g", -1)), berth.ErrInvalid)
			h.noGang("g")
			h.ok(h.s.CreateGang(gang("g", 1)))
			h.err(h.s.CreateGang(gang("g", 2)), berth.ErrExists)
			h.err(h.s.CreateGang(gang("g", 0)), berth.ErrInvalid)
			h.gangIs("g", 0, 0)
			h.noGang("")
			h.noGang("other")
		}},
		{"DeleteGang errors", func(h *hvH) {
			h.err(h.s.DeleteGang(""), berth.ErrInvalid)
			h.err(h.s.DeleteGang("g"), berth.ErrNotFound)
			h.gang("g", 1, 0)
			h.delGang("g")
			h.err(h.s.DeleteGang("g"), berth.ErrNotFound)
		}},
		// 1: ErrInvalid before ErrExists before ErrNotFound; no trace is left.
		{"CreatePod errors around gangs", func(h *hvH) {
			h.pod("x", 1)
			h.gang("g", 1, 2)
			lost := hvPodOf("y", 1)
			lost.Gang = "nope"
			h.err(h.s.CreatePod(lost), berth.ErrNotFound)
			lost.Name = "x"
			h.err(h.s.CreatePod(lost), berth.ErrExists)
			lost.CPU = -1
			h.err(h.s.CreatePod(lost), berth.ErrInvalid)
			wrong := hvPodOf("y", 1, hvPri(1))
			wrong.Gang = "g"
			h.err(h.s.CreatePod(wrong), berth.ErrInvalid)
			wrong.Name = "x"
			h.err(h.s.CreatePod(wrong), berth.ErrInvalid)
			wrong.Priority = 2
			h.err(h.s.CreatePod(wrong), berth.ErrExists)
			h.pods("x=")
			h.gangIs("g", 0, 0)
		}},
		// 1: each member is treated as by DeletePod; the name is free at once.
		{"DeleteGang ends the members", func(h *hvH) {
			h.node("n1", 4, "")
			h.gang("g", 1, 0)
			h.members("g", 1, "a", hvGrace(5))
			h.members("g", 1, "b")
			h.members("g", 1, "c", hvSel("disk=ssd"))
			h.settle("+a:n1 +b:n1")
			h.delGang("g")
			h.noGang("g")
			h.pods("a=n1*")
			h.free("n1=3")
			h.err(h.s.CreatePod(hvPodOf("a", 1)), berth.ErrExists)
			h.adv(5)
			h.pods("")
		}},
		// 6: the old terminating pods are not members of the new gang.
		{"a gang made again starts empty", func(h *hvH) {
			h.node("n1", 10, "")
			h.gang("g", 2, 0)
			h.members("g", 1, "a b", hvGrace(5))
			h.settle("+a:n1 +b:n1")
			h.delGang("g")
			h.gang("g", 2, 3)
			h.gangIs("g", 0, 0)
			h.members("g", 1, "c")
			h.settle("")
			h.members("g", 1, "d")
			h.settle("+c:n1 +d:n1")
			h.gangIs("g", 0, 2)
		}},
		// 1: for a terminating pod nothing changes, the grace is not restarted.
		{"deleting a terminating member", func(h *hvH) {
			h.node("n1", 4, "")
			h.gang("g", 1, 0)
			h.members("g", 1, "a", hvGrace(5))
			h.settle("+a:n1")
			h.del("a")
			h.adv(3)
			h.del("a")
			h.delGang("g")
			h.adv(1)
			h.pods("a=n1*")
			h.adv(1)
			h.pods("")
		}},
		{"a gang made again queues anew", func(h *hvH) {
			h.gang("g", 1, 0)
			h.pod("x", 2)
			h.delGang("g")
			h.gang("g", 1, 0)
			h.members("g", 2, "m")
			h.node("n1", 2, "")
			h.settle("+x:n1")
		}},
		// 1: names are per kind of object.
		{"separate name spaces", func(h *hvH) {
			h.node("a", 4, "")
			h.gang("a", 1, 0)
			h.members("a", 1, "a")
			h.settle("+a:a")
			h.gangIs("a", 0, 1)
		}},
		{"counts follow the members", func(h *hvH) {
			h.node("n1", 2, "")
			h.gang("g", 1, 0)
			h.members("g", 1, "a b c")
			h.settle("+a:n1 +b:n1")
			h.gangIs("g", 1, 2)
			h.del("b")
			h.gangIs("g", 1, 1)
			h.settle("+c:n1")
			h.gangIs("g", 0, 2)
			h.rm("n1")
			h.gangIs("g", 0, 0)
			h.pods("")
		}},
		{"deleting a nominated gang frees the room", func(h *hvH) {
			h.node("n1", 4, "")
			h.pod("v", 2, hvGrace(5))
			h.settle("+v:n1")
			h.gang("g", 1, 5)
			h.members("g", 4, "m")
			h.settle("-v:n1 ~m:n1")
			h.pod("y", 2, hvPri(1))
			h.settle("")
			h.delGang("g")
			h.settle("+y:n1")
			h.pods("v=n1* y=n1")
		}},
		// 1: Pods in order of creation, Nodes in order of name.
		{"order of the queries", func(h *hvH) {
			h.node("n2", 1, "")
			h.node("n10", 1, "")
			h.node("n1", 1, "")
			h.free("n1=1 n10=1 n2=1")
			h.gang("g", 5, 0)
			h.pod("c", 1, hvSel("x=y"))
			h.members("g", 1, "b")
			h.pod("a", 1, hvSel("x=y"))
			h.pods("c= b= a=")
			h.del("c")
			h.pod("c", 1, hvSel("x=y"))
			h.pods("b= a= c=")
		}},
	})
}

// --- 12: gangs that had to wait ---

// hvPair is a gang of two members of 2 CPU that need each other.
func hvPair(h *hvH, opts ...hvOpt) {
	h.gang("g", 2, 0)
	h.members("g", 2, "m1 m2", opts...)
}

const hvBoth = "+m1:n1 +m2:n1"

func TestHidden12GangWaitersAreReconsidered(t *testing.T) {
	even := hvSpread("zone", "app=g", 1)
	hvRun(t, []hvCase{
		// 4: whatever the reason was why it had to wait, Settle tries again.
		{"a node is added", func(h *hvH) {
			h.node("n1", 2, "")
			hvPair(h)
			h.settle("")
			h.node("n2", 2, "")
			h.settle("+m1:n1 +m2:n2")
		}},
		{"a node is uncordoned", func(h *hvH) {
			h.add(hvCordoned(hvN("n1", 4, "")))
			hvPair(h)
			h.settle("")
			h.upd(hvN("n1", 4, ""))
			h.settle(hvBoth)
		}},
		{"a node gets the label", func(h *hvH) {
			h.node("n1", 4, "")
			hvPair(h, hvSel("disk=ssd"))
			h.settle("")
			h.upd(hvN("n1", 4, "disk=ssd"))
			h.settle(hvBoth)
		}},
		{"a pod is deleted", func(h *hvH) {
			h.node("n1", 4, "")
			h.pod("x", 1)
			h.settle("+x:n1")
			hvPair(h)
			h.settle("")
			h.del("x")
			h.settle(hvBoth)
		}},
		{"a terminating pod is gone", func(h *hvH) {
			h.node("n1", 4, "")
			h.pod("x", 1, hvGrace(4))
			h.settle("+x:n1")
			hvPair(h)
			h.del("x")
			h.settle("")
			h.adv(3)
			h.settle("")
			h.adv(1)
			h.settle(hvBoth)
		}},
		{"the affinity target gets bound", func(h *hvH) {
			h.node("n1", 10, "")
			hvPair(h, hvAff("host", "app=t"))
			h.settle("")
			h.pod("t", 1, hvL("app=t"))
			h.settle("+t:n1 +m1:n1 +m2:n1")
		}},
		// 2: a terminating pod still repels.
		{"the anti-affinity target disappears", func(h *hvH) {
			h.node("n1", 10, "")
			h.pod("x", 1, hvL("app=z"), hvGrace(3))
			h.settle("+x:n1")
			hvPair(h, hvAnti("host", "app=z"))
			h.settle("")
			h.del("x")
			h.settle("")
			h.adv(3)
			h.settle(hvBoth)
		}},
		{"a spread count drops", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.add(hvCordoned(hvN("n2", 10, "zone=b")))
			h.pod("x", 1, hvL("app=g"), hvGrace(5), hvOn1("n1"))
			h.settle("+x:n1")
			hvPair(h, hvL("app=g"), hvSpread("zone", "app=g", 2))
			h.settle("")
			h.del("x")
			h.settle(hvBoth)
		}},
		{"an empty domain disappears", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.add(hvCordoned(hvN("n2", 10, "zone=b")))
			hvPair(h, hvL("app=g"), even)
			h.settle("")
			h.upd(hvCordoned(hvN("n2", 10, "")))
			h.settle(hvBoth)
		}},
		{"a member is replaced by a smaller one", func(h *hvH) {
			h.node("n1", 4, "")
			h.gang("g", 2, 0)
			h.members("g", 2, "m1")
			h.members("g", 3, "m2")
			h.settle("")
			h.del("m2")
			h.members("g", 2, "m3")
			h.settle("+m1:n1 +m3:n1")
		}},
		{"the nomination ahead ends", func(h *hvH) {
			hvNom(h, 9)
			h.gang("g", 2, 1)
			h.members("g", 1, "m1 m2")
			h.settle("")
			h.del("u")
			h.settle(hvBoth)
		}},
		// 4: the eviction by a unit ahead removes what was in the way.
		{"another unit evicts the blocker", func(h *hvH) {
			h.node("n1", 10, "")
			h.pod("x", 1, hvL("app=z"))
			h.settle("+x:n1")
			hvPair(h, hvAnti("host", "app=z"))
			h.settle("")
			h.pod("u", 1, hvPri(5), hvAnti("host", "app=z"))
			h.settle("-x:n1 ~u:n1 +u:n1 +m1:n1 +m2:n1")
		}},
		{"a later gang provides the affinity", func(h *hvH) {
			h.node("n1", 10, "")
			hvPair(h, hvAff("host", "app=h"))
			h.gang("h", 2, 0)
			h.members("h", 1, "h1 h2", hvL("app=h"))
			h.settle("+h1:n1 +h2:n1 +m1:n1 +m2:n1")
		}},
	})
}

// --- 13: the old behaviour and copies ---

func TestHidden13ExistingBehaviour(t *testing.T) {
	hvRun(t, []hvCase{
		// 4: most free CPU, by name among equals, ranked anew for every pod.
		{"single pods by free CPU and name", func(h *hvH) {
			h.node("nb", 10, "")
			h.node("na", 10, "")
			h.many("p1 p2 p3", 4)
			h.settle("+p1:na +p2:nb +p3:na")
		}},
		// 1
		{"errors of node calls", func(h *hvH) {
			h.err(h.s.AddNode(berth.Node{}), berth.ErrInvalid)
			h.err(h.s.AddNode(berth.Node{Name: "n1", CPU: -1}), berth.ErrInvalid)
			h.err(h.s.AddNode(berth.Node{Name: "n1", Memory: -1}), berth.ErrInvalid)
			h.node("n1", 4, "")
			h.err(h.s.AddNode(hvN("n1", 9, "")), berth.ErrExists)
			h.err(h.s.AddNode(berth.Node{Name: "n1", CPU: -1}), berth.ErrInvalid)
			h.err(h.s.UpdateNode(hvN("n2", 1, "")), berth.ErrNotFound)
			h.err(h.s.UpdateNode(berth.Node{Name: "n2", CPU: -1}), berth.ErrInvalid)
			h.err(h.s.RemoveNode("n2"), berth.ErrNotFound)
			h.err(h.s.RemoveNode(""), berth.ErrInvalid)
			h.err(h.s.DeletePod("p"), berth.ErrNotFound)
			h.err(h.s.DeletePod(""), berth.ErrInvalid)
			h.err(h.s.Advance(-1), berth.ErrInvalid)
			h.free("n1=4")
		}},
		{"invalid pods", func(h *hvH) {
			for _, o := range []hvOpt{
				hvGrace(-1), hvMem(-1), hvAff("", "a=b"), hvAnti("", "a=b"),
				hvSpread("", "a=b", 1), hvSpread("zone", "a=b", 0), hvSpreadMin("zone", "a=b", 1, -1),
			} {
				h.err(h.s.CreatePod(hvPodOf("p", 1, o)), berth.ErrInvalid)
			}
			h.err(h.s.CreatePod(hvPodOf("p", -1)), berth.ErrInvalid)
			h.err(h.s.CreatePod(hvPodOf("", 1)), berth.ErrInvalid)
			h.pods("")
			h.pod("p", 1, hvSpread("zone", "a=b", 1))
		}},
		// 2
		{"terminating pods and time", func(h *hvH) {
			h.node("n1", 4, "")
			h.pod("a", 3, hvGrace(3))
			h.settle("+a:n1")
			h.del("a")
			h.del("a")
			h.pods("a=n1*")
			h.free("n1=1")
			h.err(h.s.CreatePod(hvPodOf("a", 1)), berth.ErrExists)
			h.adv(2)
			h.adv(0)
			h.pods("a=n1*")
			h.adv(1)
			h.pods("")
			if h.s.Now() != 3 {
				h.failf("Now() is %d, want 3", h.s.Now())
			}
			h.pod("a", 1)
			h.settle("+a:n1")
		}},
		// 3 rule 3
		{"affinity and the first of its kind", func(h *hvH) {
			h.node("n1", 10, "zone=a")
			h.node("n2", 10, "zone=b")
			h.many("p1 p2", 1, hvL("app=w"), hvAff("zone", "app=w"))
			h.pod("p3", 1, hvAff("zone", "app=nobody"))
			h.settle("+p1:n1 +p2:n1")
			h.pods("p1=n1 p2=n1 p3=")
		}},
		// 3 rule 3: the first of its kind still needs a node in a domain.
		{"the first of its kind needs a domain", func(h *hvH) {
			h.node("n1", 20, "")
			h.node("n2", 5, "zone=a")
			h.pod("p", 1, hvL("app=w"), hvAff("zone", "app=w"))
			h.settle("+p:n2")
		}},
		// 2
		{"terminating pods repel but do not attract", func(h *hvH) {
			h.node("n1", 10, "")
			h.pod("t", 1, hvL("app=t"), hvGrace(5))
			h.settle("+t:n1")
			h.del("t")
			h.pod("y", 1, hvAff("host", "app=t"))
			h.pod("z", 1, hvAnti("host", "app=t"))
			h.settle("")
			h.node("n2", 10, "")
			h.settle("+z:n2")
		}},
		// 3 rule 4: both directions; a node without the key meets the term.
		{"anti-affinity both ways", func(h *hvH) {
			h.node("n1", 20, "zone=a")
			h.node("n2", 10, "zone=a")
			h.node("n3", 5, "")
			h.pod("x", 1, hvAnti("zone", "app=y"), hvOn1("n1"))
			h.pod("y", 1, hvL("app=y"))
			h.settle("+x:n1 +y:n3")
		}},
		// 3 rule 1
		{"taints, cordons and selectors", func(h *hvH) {
			h.add(hvTainted(hvN("n1", 20, "")))
			h.add(hvCordoned(hvN("n2", 15, "")))
			h.node("n3", 10, "disk=ssd")
			h.node("n4", 5, "")
			h.pod("p1", 1)
			h.pod("p2", 1, hvTol)
			h.pod("p3", 1, hvSel("disk=ssd"))
			h.settle("+p1:n3 +p2:n1 +p3:n3")
		}},
		// 4
		{"a single pod evicts as little as it can", func(h *hvH) {
			h.node("n1", 6, "")
			h.pod("v1", 2, hvPri(1))
			h.many("v2 v3", 2)
			h.settle("+v1:n1 +v2:n1 +v3:n1")
			h.pod("u", 2, hvPri(2))
			h.settle("-v3:n1 ~u:n1 +u:n1")
		}},
		// 1, 3 rule 2: pods stay; an overcommitted node takes not even a pod
		// that requests nothing.
		{"overcommitted node", func(h *hvH) {
			h.node("n1", 4, "")
			h.pod("x", 4)
			h.settle("+x:n1")
			h.upd(hvN("n1", 2, ""))
			h.free("n1=-2")
			h.pod("y", 0)
			h.settle("")
			h.pods("x=n1 y=")
			h.upd(hvN("n1", 4, ""))
			h.settle("+y:n1")
		}},
		{"removing a node drops its pods", func(h *hvH) {
			h.node("n1", 4, "")
			h.many("a b", 1, hvGrace(5))
			h.settle("+a:n1 +b:n1")
			h.del("a")
			h.rm("n1")
			h.pods("")
			h.pod("a", 1)
			h.pods("a=")
		}},
		// 1: the cluster keeps its own copies of nodes.
		{"copies of nodes", func(h *hvH) {
			n := hvTainted(hvN("n1", 4, "disk=ssd"))
			h.add(n)
			n.Labels["disk"] = "hdd"
			n.Taints[0] = "other"
			h.pod("p", 1, hvSel("disk=ssd"), hvTol)
			h.settle("+p:n1")
			u := hvTainted(hvN("n1", 4, "disk=nvme"))
			h.upd(u)
			u.Labels["disk"] = "hdd"
			u.Taints[0] = "other"
			h.pod("q", 1, hvSel("disk=nvme"), hvTol)
			h.settle("+q:n1")
		}},
		// 1: and of pods, down to the selectors inside slices.
		{"copies of pods", func(h *hvH) {
			h.add(hvTainted(hvN("n1", 10, "zone=a,disk=ssd")))
			h.node("n2", 5, "zone=b")
			base := hvPodOf("base", 1, hvL("app=a"), hvSel("disk=ssd"), hvTol)
			h.ok(h.s.CreatePod(base))
			base.Labels["app"], base.NodeSelector["disk"], base.Tolerations[0] = "zz", "zz", "zz"
			h.settle("+base:n1")

			q := hvPodOf("q", 1, hvTol, hvAff("zone", "app=a"))
			h.ok(h.s.CreatePod(q))
			q.Affinity[0].Selector["app"] = "zz"
			q.Affinity[0] = berth.Term{TopologyKey: "none"}
			h.settle("+q:n1")

			r := hvPodOf("r", 1, hvTol, hvAnti("host", "app=a"))
			h.ok(h.s.CreatePod(r))
			r.AntiAffinity[0].Selector["app"] = "zz"
			r.AntiAffinity[0] = berth.Term{TopologyKey: "none"}
			h.settle("+r:n2")

			h.many("x1 x2", 1, hvL("app=s"), hvOn1("n1"), hvTol)
			h.settle("+x1:n1 +x2:n1")
			s := hvPodOf("s", 1, append(hvS(1), hvTol)...)
			h.ok(h.s.CreatePod(s))
			s.Labels["app"] = "zz"
			s.Spread[0].Selector["app"] = "zz"
			s.Spread[0] = berth.Spread{TopologyKey: "none", MaxSkew: 99}
			h.settle("+s:n2")
		}},
	})
}
