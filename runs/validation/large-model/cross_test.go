// Random small instances: the counting choice against the exhaustive one.
package berth

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
)

type instance struct {
	m       *Cluster
	members []*hvPod
	need    int
	ahead   []hvPlace
}

func build(seed uint64) instance {
	r := rand.New(rand.NewPCG(seed, 77))
	pct := func(n int) bool { return r.IntN(100) < n }
	one := func(s ...string) string { return s[r.IntN(len(s))] }
	// Mostly small, so that the exhaustive side can do very many; a few of 6 by 6.
	nodes, members := 2+r.IntN(3), 2+r.IntN(3)
	switch k := r.IntN(100); {
	case k < 1:
		nodes, members = 6, 6
	case k < 5:
		nodes, members = 6, 4+r.IntN(2)
	case k < 20:
		nodes, members = 4+r.IntN(2), 4+r.IntN(2)
	}
	m := New()
	zones := 1 + r.IntN(4)
	for i := range nodes {
		n := Node{Name: "n" + strconv.Itoa(i), CPU: r.IntN(8), Memory: 2 + r.IntN(10), Labels: map[string]string{}}
		if pct(95) {
			n.Labels["host"] = n.Name
		}
		if pct(90) {
			n.Labels["zone"] = "z" + strconv.Itoa(r.IntN(zones))
		}
		if pct(30) {
			n.Labels["disk"] = "ssd"
		}
		if pct(7) {
			n.Taints = []string{"t"}
		}
		n.Cordoned = pct(7)
		m.nodes = append(m.nodes, n)
	}
	// Zones lie within regions, and hosts within zones. Now and then a node has
	// no zone; if hosts are to nest, it has no host label either.
	strict := pct(92)
	for _, n := range m.nodes {
		if z, ok := n.Labels["zone"]; ok {
			n.Labels["region"] = "r" + strconv.Itoa(int(z[1]-'0')/2)
		} else {
			if strict {
				delete(n.Labels, "host")
			}
			if pct(40) {
				n.Labels["region"] = "r" + strconv.Itoa(r.IntN(2))
			}
		}
	}
	other := func(i int) *hvPod {
		p := Pod{Name: "o" + strconv.Itoa(i), CPU: r.IntN(3), Memory: r.IntN(2), Labels: map[string]string{}}
		if pct(75) {
			p.Labels["app"] = one("g", "g", "x", "y")
		}
		if pct(30) {
			p.Labels["tier"] = "w"
		}
		if pct(8) {
			p.AntiAffinity = []Term{{Selector: map[string]string{"app": one("g", "x")}, TopologyKey: one("zone", "host")}}
		}
		return &hvPod{spec: p, phase: Running, node: "n" + strconv.Itoa(r.IntN(nodes))}
	}
	for i := range r.IntN(8) {
		p := other(i)
		if pct(15) {
			p.phase = Terminating
		}
		m.pods = append(m.pods, p)
	}
	var ahead []hvPlace
	if pct(40) {
		for i := range 1 + r.IntN(4) {
			p := other(100 + i)
			ahead = append(ahead, hvPlace{p, p.node})
		}
	}
	t := Pod{Gang: "g", CPU: []int{0, 1, 1, 1, 2, 3}[r.IntN(6)], Memory: []int{0, 0, 1, 2}[r.IntN(4)], Labels: map[string]string{}}
	if pct(90) {
		t.Labels["app"] = "g"
	}
	if pct(90) {
		t.Labels["tier"] = "w"
	}
	if pct(12) {
		t.NodeSelector = map[string]string{"disk": "ssd"}
	}
	if pct(15) {
		t.Tolerations = []string{"t"}
	}
	if pct(10) {
		t.AntiAffinity = []Term{{Selector: map[string]string{"app": one("x", "y")}, TopologyKey: one("zone", "host")}}
	}
	spread := func(key string) Spread {
		s := Spread{Selector: map[string]string{"app": "g"}, TopologyKey: key, MaxSkew: []int{1, 1, 1, 2, 3}[r.IntN(5)]}
		switch {
		case pct(10):
			s.Selector = map[string]string{"app": "x"}
		case pct(8):
			s.Selector = map[string]string{}
		case pct(25):
			s.Selector = map[string]string{"tier": "w"}
		}
		if pct(25) {
			s.MinDomains = 1 + r.IntN(6)
		}
		return s
	}
	switch k := r.IntN(100); {
	case k < 6:
	case k < 45:
		t.Spread = []Spread{spread(one("zone", "zone", "host", "region"))}
	default:
		pair := [][2]string{{"zone", "host"}, {"region", "zone"}, {"region", "host"}, {"zone", "zone"}, {"host", "zone"}}[r.IntN(5)]
		t.Spread = []Spread{spread(pair[0]), spread(pair[1])}
	}
	in := instance{m: m, ahead: ahead}
	for i := range members {
		spec := t
		spec.Name = "m" + strconv.Itoa(i)
		in.members = append(in.members, &hvPod{spec: spec, phase: Pending})
	}
	in.need = 1 + r.IntN(members)
	return in
}

func TestCountAgainstExhaustive(t *testing.T) {
	total := 200000
	if s := os.Getenv("CROSS_N"); s != "" {
		total, _ = strconv.Atoi(s)
	}
	const workers = 8
	var mu sync.Mutex
	var wg sync.WaitGroup
	seen := map[string]int{}
	differences := 0
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := map[string]int{}
			for i := w; i < total; i += workers {
				in := build(uint64(i))
				world := in.m.world(nil)
				if !in.m.countable(in.members) {
					local["not countable"]++
					continue
				}
				want, wok := in.m.chooseExhaustive(in.members, in.need, world, in.ahead, false)
				got, gok := in.m.chooseCount(in.members, in.need, world, in.ahead, false)
				_, any := in.m.chooseCount(in.members, in.need, world, in.ahead, true)
				local["compared"]++
				// The naive searches only measure how hard a case is; a wrong one
				// would look hard, so they are checked as well.
				if os.Getenv("CROSS_NAIVE") == "1" {
					for _, bounded := range []bool{false, true} {
						n, nok := in.m.chooseNaive(in.members, in.need, world, in.ahead, false, bounded)
						if nok != wok || !slices.Equal(want, n) {
							mu.Lock()
							differences++
							if differences < 5 {
								t.Errorf("seed %d: exhaustive %v %v, naive(bounded %v) %v %v", i, show(want), wok, bounded, show(n), nok)
							}
							mu.Unlock()
						}
					}
				}
				spec := in.members[0].spec
				c := in.m.prepare(in.members, world, in.ahead)
				switch {
				case !wok:
					local["no placement"]++
				case len(want) < len(in.members):
					local["partial placement"]++
				default:
					local["all placed"]++
				}
				if len(in.ahead) > 0 {
					local["with nominated pods"]++
					if wok {
						local["with nominated pods, placement found"]++
					}
				}
				kind := fmt.Sprintf("%d constraints, %d of them counting the members", len(spec.Spread), len(c.limits))
				local[kind]++
				if wok {
					local[kind+", placement found"]++
					if len(want) < len(in.members) {
						local[kind+", partial"]++
					}
					if len(in.ahead) > 0 {
						local[kind+", with nominated pods"]++
					}
				}
				for _, l := range c.limits {
					if l.forced {
						local["fewer domains than MinDomains"]++
						break
					}
				}
				if len(c.limits) == 2 && len(c.limits[0].base[0]) >= 2 && len(c.limits[1].base[0]) > len(c.limits[0].base[0]) && wok {
					local["two counting, 2+ outer domains and more inner ones, placement found"]++
				}
				if len(in.m.nodes) == 6 && len(in.members) == 6 {
					local["6 nodes, 6 members"]++
				}
				if wok != gok || wok != any || !slices.Equal(want, got) {
					mu.Lock()
					differences++
					if differences < 5 {
						t.Errorf("seed %d: exhaustive %v %v, count %v %v (exists %v)", i, show(want), wok, show(got), gok, any)
					}
					mu.Unlock()
				}
			}
			mu.Lock()
			for k, v := range local {
				seen[k] += v
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	keys := []string{}
	for k := range seen {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Printf("%8d  %s\n", seen[k], k)
	}
	fmt.Printf("%8d  differences\n", differences)
}

func show(places []hvPlace) []string {
	var out []string
	for _, pl := range places {
		out = append(out, pl.node)
	}
	return out
}
