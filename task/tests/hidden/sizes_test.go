// Section 7: the sizes up to which Settle has to answer within ten seconds.
// The literal model is too slow here. The expectations were derived by hand
// (the reason is given above each case) and confirmed with a separate
// large-scale model. The limit per case is twice the time of the contract.
package tests

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"berth"
)

func hvID(prefix string, i int) string { return fmt.Sprintf("%s%02d", prefix, i) }

// hvGrid adds the nodes n00.. with the given CPU and zone.
func hvGrid(h *hvH, count int, cpu, zone func(int) int) {
	for i := range count {
		h.node(hvID("n", i), cpu(i), "zone="+hvID("z", zone(i)))
	}
}

func hvSame(v int) func(int) int { return func(int) int { return v } }
func hvPer(n int) func(int) int  { return func(i int) int { return i / n } }

// hvCrew creates the members prefix00.. of a gang.
func hvCrew(h *hvH, gang, prefix string, count, cpu int, opts ...hvOpt) {
	for i := range count {
		h.members(gang, cpu, hvID(prefix, i), opts...)
	}
}

// hvEvents lists one event per pod prefix<first>.., on the node node(i).
func hvEvents(sign, prefix string, first, count int, node func(int) int) []string {
	var events []string
	for i := range count {
		events = append(events, sign+hvID(prefix, first+i)+":"+hvID("n", node(i)))
	}
	return events
}

func hvJoin(lists ...[]string) string { return strings.Join(slices.Concat(lists...), " ") }

// hvPinned creates the pods prefix00.., each bound to the node node(i).
func hvPinned(h *hvH, prefix string, count, cpu int, node func(int) int, opts ...hvOpt) []string {
	for i := range count {
		h.pod(hvID(prefix, i), cpu, append([]hvOpt{hvOn1(hvID("n", node(i)))}, opts...)...)
	}
	return hvEvents("+", prefix, 0, count, node)
}

// hvTwoAhead leaves 20 single pods of priority 5 nominated, two in each of the
// zones z10..z19, and one pod "app=g" running in each of the zones z00..z09.
// Zone i is made of n(2i) and n(2i+1). The nodes of z10..z19 are the larger
// ones and rank first.
func hvTwoAhead(h *hvH) {
	hvGrid(h, 40, func(i int) int { return 10 + 10*(i/20) }, hvPer(2))
	x := hvPinned(h, "x", 10, 1, func(i int) int { return 2 * i }, hvL("app=g"))
	v := hvPinned(h, "v", 20, 1, func(i int) int { return 20 + i }, hvL("app=v"), hvGrace(100))
	h.settle(hvJoin(x, v))
	var events []string
	for i := range 20 {
		node := hvID("n", 20+i)
		h.pod(hvID("u", i), 1, hvPri(5), hvL("app=g"), hvOn1(node), hvAnti("host", "app=v"))
		events = append(events, "-"+hvID("v", i)+":"+node, "~"+hvID("u", i)+":"+node)
	}
	h.settle(hvJoin(events))
}

// hvEight builds n0..n7, two per zone z0..z3, each with the same capacity.
func hvEight(h *hvH, cpu int) {
	for i := range 8 {
		h.node(fmt.Sprintf("n%d", i), cpu, fmt.Sprintf("zone=z%d", i/2))
	}
}

// hvOthers creates pods o00.. and expects them on the nodes in turn, which is
// what "most free CPU, then by name" gives for equal nodes and equal pods.
func hvOthers(h *hvH, count, nodes int) {
	var events []string
	for i := range count {
		h.pod(fmt.Sprintf("o%02d", i), 1)
		events = append(events, fmt.Sprintf("+o%02d:n%d", i, i%nodes))
	}
	h.settle(strings.Join(events, " "))
}

// hvAlike creates a gang of eight members that differ in their names only.
func hvAlike(h *hvH, cpu int, opts ...hvOpt) {
	h.gang("g", 8, 1)
	h.members("g", cpu, "m0 m1 m2 m3 m4 m5 m6 m7", append([]hvOpt{hvL("app=g")}, opts...)...)
}

// hvSpreadOut is where eight alike members go, one per node, after hvOthers
// with 20 pods: n4..n7 have the most free CPU.
const hvSpreadOut = "+m0:n4 +m1:n5 +m2:n6 +m3:n7 +m4:n0 +m5:n1 +m6:n2 +m7:n3"

// hvSmallSizes are the first two tiers of section 7.
func hvSmallSizes() []hvCase {
	apart := hvAnti("host", "app=g")
	return []hvCase{
		{"8 alike members on 8 nodes", func(h *hvH) {
			hvEight(h, 100)
			hvOthers(h, 20, 8)
			hvAlike(h, 1, apart)
			h.settle(hvSpreadOut)
		}},
		// 5: the cordoned node stays an empty domain, so no other node may take
		// two members: seven places for eight, with every candidate gone too.
		{"8 alike members, spread over hosts cannot hold", func(h *hvH) {
			hvEight(h, 100)
			hvOthers(h, 20, 8)
			h.upd(hvCordoned(hvN("n7", 100, "zone=z3")))
			hvAlike(h, 1, hvSpread("host", "app=g", 1))
			h.settle("")
			h.upd(hvN("n7", 100, "zone=z3"))
			h.settle(hvSpreadOut)
		}},
		// 5: zone z3 stays empty, so each other zone takes two members at most.
		{"8 alike members, spread over zones cannot hold", func(h *hvH) {
			hvEight(h, 100)
			hvOthers(h, 20, 8)
			h.upd(hvCordoned(hvN("n6", 100, "zone=z3")))
			h.upd(hvCordoned(hvN("n7", 100, "zone=z3")))
			hvAlike(h, 1, hvSpread("zone", "app=g", 2))
			h.settle("")
		}},
		// 3: q cannot be evicted, so only seven nodes take a member.
		{"8 alike members, anti-affinity leaves seven nodes", func(h *hvH) {
			hvEight(h, 100)
			h.pod("q", 1, hvL("app=q"), hvPri(9), hvOn1("n3"))
			h.settle("+q:n3")
			for i := range 19 {
				h.pod(fmt.Sprintf("o%02d", i), 1)
			}
			h.s.Settle()
			h.calls++
			hvAlike(h, 1, apart, hvAnti("host", "app=q"))
			h.settle("")
			h.gangIs("g", 8, 0)
		}},
		// 4: eight big pods have to go, twelve empty ones are put back.
		{"8 alike members evict 8 of 20 pods", func(h *hvH) {
			hvEight(h, 10)
			var first, evicted, nominated, bound []string
			for i := range 8 {
				h.pod(fmt.Sprintf("b%d", i), 10)
				first = append(first, fmt.Sprintf("+b%d:n%d", i, i))
				evicted = append(evicted, fmt.Sprintf("-b%d:n%d", i, i))
				nominated = append(nominated, fmt.Sprintf("~m%d:n%d", i, i))
				bound = append(bound, fmt.Sprintf("+m%d:n%d", i, i))
			}
			for i := range 12 {
				h.pod(fmt.Sprintf("s%02d", i), 0)
				first = append(first, fmt.Sprintf("+s%02d:n0", i))
			}
			h.settle(strings.Join(first, " "))
			hvAlike(h, 10, apart)
			h.settle(strings.Join(append(append(evicted, nominated...), bound...), " "))
		}},
		// 4: five different members, one per node with at most 1 CPU left used.
		{"5 different members evict among 20 pods on 6 nodes", func(h *hvH) {
			for i := range 6 {
				h.node(fmt.Sprintf("n%d", i), 10, "zone=a")
			}
			hvOthers(h, 20, 6)
			h.gang("g", 5, 1)
			h.members("g", 9, "m0", hvL("app=m0"), hvMem(1))
			h.members("g", 9, "m1", hvL("app=m1"), hvMem(2))
			h.members("g", 9, "m2", hvL("app=m2"), hvMem(3), hvAnti("host", "app=m3"))
			h.members("g", 9, "m3", hvL("app=m3"), hvMem(4))
			h.members("g", 9, "m4", hvL("app=m4"), hvMem(5), hvAff("zone", "app=m0"))
			h.settle("-o07:n1 -o08:n2 -o09:n3 -o10:n4 -o11:n5 -o13:n1 -o14:n2 -o15:n3 -o16:n4 -o17:n5 -o19:n1" +
				" ~m0:n1 ~m1:n2 ~m2:n3 ~m3:n4 ~m4:n5 +m0:n1 +m1:n2 +m2:n3 +m3:n4 +m4:n5")
		}},
		// 3: five members kept apart by zone, but there are only four zones.
		{"5 different members, four zones only", func(h *hvH) {
			for i, zone := range []string{"a", "a", "b", "b", "c", "d"} {
				h.node(fmt.Sprintf("n%d", i), 10, "zone="+zone)
			}
			hvOthers(h, 20, 6)
			h.gang("g", 5, 1)
			for i := range 5 {
				h.members("g", 1+i, fmt.Sprintf("m%d", i), hvL("app=g"), hvAnti("zone", "app=g"))
			}
			h.settle("")
			h.gangIs("g", 5, 0)
		}},
	}
}

// hvLargeSizes are the third tier: up to 40 nodes, 40 alike members and 80
// other pods, with one spread constraint or two nested ones.
func hvLargeSizes() []hvCase {
	g := hvL("app=g")
	even := hvSpread("zone", "app=g", 1)
	perHost := hvSpread("host", "app=g", 1)
	twice := func(i int) int { return i / 2 }
	// Where members go in the cases built on hvTwoAhead: first the zones
	// z10..z19, on their first node, then z00..z09, on their second one.
	ahead := func(perZone int) func(int) int {
		return func(i int) int {
			if group := i / perZone; group < 10 {
				return 20 + 2*group
			}
			return 2*(i/perZone-10) + 1
		}
	}
	return []hvCase{
		// --- one constraint ---

		// 5: with 40 members two per zone is balanced. A third one on n00 needs
		// two in every other zone, 41 in all; the small nodes stay empty.
		{"40 alike members, two in each of 20 zones", func(h *hvH) {
			hvGrid(h, 40, func(i int) int { return 5 - 4*(i/20) }, func(i int) int { return i % 20 })
			h.gang("g", 40, 0)
			hvCrew(h, "g", "m", 40, 1, g, even)
			h.settle(hvJoin(hvEvents("+", "m", 0, 40, twice)))
		}},
		// 5: zone z19 takes one member, so every other zone takes two: 39 of
		// the 40, although n00 has room for ten.
		{"39 of 40: one small zone caps the others", func(h *hvH) {
			hvGrid(h, 20, func(i int) int { return 10 - 9*(i/19) }, hvPer(1))
			h.gang("g", 30, 0)
			hvCrew(h, "g", "m", 40, 1, g, even)
			h.settle(hvJoin(hvEvents("+", "m", 0, 39, twice)))
			h.gangIs("g", 1, 39)
		}},
		// 4, 5: as the cluster is, zones z00..z09 hold 1 and the others 0; with
		// the nominated pods it is 1 and 2. Both hold only if every zone gets
		// the same number of members, so n20 takes two, not the three that the
		// cluster as it is would allow. Taking members one by one places none.
		{"40 alike members judged with and without nominated pods", func(h *hvH) {
			hvTwoAhead(h)
			h.gang("g", 40, 0)
			hvCrew(h, "g", "m", 40, 1, g, even)
			h.settle(hvJoin(hvEvents("+", "m", 0, 40, ahead(2))))
		}},
		// As above, the number placed is a multiple of the 20 zones.
		{"20 of 39 members beside nominated pods", func(h *hvH) {
			hvTwoAhead(h)
			h.gang("g", 20, 0)
			hvCrew(h, "g", "m", 39, 1, g, even)
			h.settle(hvJoin(hvEvents("+", "m", 0, 20, ahead(1))))
			h.gangIs("g", 19, 20)
		}},
		// 4, 5: every zone needs a member, so one CPU per zone has to be freed:
		// the youngest pod of each zone stays out.
		{"20 members evict one pod of four in every zone", func(h *hvH) {
			hvGrid(h, 40, hvSame(2), hvPer(2))
			for i := range 80 {
				h.pod(hvID("o", i), 1)
			}
			h.settle(hvJoin(hvEvents("+", "o", 0, 80, func(i int) int { return i % 40 })))
			h.gang("g", 20, 1)
			hvCrew(h, "g", "m", 20, 1, g, even)
			odd := func(i int) int { return 2*i + 1 }
			var evicted []string
			for i := range 20 {
				evicted = append(evicted, "-"+hvID("o", 41+2*i)+":"+hvID("n", odd(i)))
			}
			h.settle(hvJoin(evicted, hvEvents("~", "m", 0, 20, odd), hvEvents("+", "m", 0, 20, odd)))
		}},
		// 5: fewer domains than MinDomains, so zone i takes 5 minus the pods
		// it holds already; 33 in all, each on the freest node of its zone.
		{"33 of 40 with fewer domains than MinDomains", func(h *hvH) {
			hvGrid(h, 40, func(i int) int { return 20 - i%5 }, hvPer(5))
			var running, bound []string
			placed := 0
			for zone, already := range []int{0, 1, 2, 0, 1, 2, 0, 1} {
				for k := range already {
					name := fmt.Sprintf("x%d%d", zone, k)
					h.pod(name, 1, hvL("app=g"), hvOn1(hvID("n", 5*zone+4)))
					running = append(running, "+"+name+":"+hvID("n", 5*zone+4))
				}
				bound = append(bound, hvEvents("+", "m", placed, 5-already, hvSame(5*zone))...)
				placed += 5 - already
			}
			h.settle(hvJoin(running))
			h.gang("g", 30, 0)
			hvCrew(h, "g", "m", 40, 1, g, hvSpreadMin("zone", "app=g", 5, 10))
			h.settle(hvJoin(bound))
			h.gangIs("g", 7, 33)
		}},
		// 5, 6: four members run on, so 16 are needed. With one CPU left in
		// zone z09 the zones take 0+1+1+2*6+1 = 15. With n36 open every zone
		// takes at least 3 minus what runs there, and the 4 spare members go to
		// the zones that come first in the ranking.
		{"running members counted, one short and then all", func(h *hvH) {
			hvGrid(h, 40, hvSame(10), hvPer(4))
			h.gang("g", 20, 0)
			hvCrew(h, "g", "a", 20, 1, g, even)
			h.settle(hvJoin(hvEvents("+", "a", 0, 20, func(i int) int { return 4 * (i / 2) })))
			for i := range 20 {
				if i != 0 && i != 1 && i != 2 && i != 4 {
					h.del(hvID("a", i))
				}
			}
			h.pod("f", 9, hvPri(1), hvOn1("n39"))
			h.settle("+f:n39")
			for i := 36; i < 39; i++ {
				h.upd(hvCordoned(hvN(hvID("n", i), 10, "zone=z09")))
			}
			hvCrew(h, "g", "k", 30, 1, g, even)
			h.settle("")
			h.upd(hvN("n36", 10, "zone=z09"))
			nodes := []int{1, 1}
			for _, zone := range []struct{ node, members int }{
				{5, 3}, {9, 3}, {12, 4}, {16, 3}, {20, 3}, {24, 3}, {28, 3}, {32, 3}, {36, 3},
			} {
				nodes = append(nodes, slices.Repeat([]int{zone.node}, zone.members)...)
			}
			h.settle(hvJoin(hvEvents("+", "k", 0, 30, func(i int) int { return nodes[i] })))
		}},

		// --- two nested constraints ---

		// 5: zone z09 has one host. If every host got a member, a zone of four
		// hosts held four times the lowest host count m, and at most m+2; so
		// some host stays empty, hosts take one, z09 one and the others two: 19.
		{"hosts in zones: one small zone allows 19, not 20", func(h *hvH) {
			hvGrid(h, 37, hvSame(10), hvPer(4))
			h.gang("g", 20, 0)
			hvCrew(h, "g", "m", 40, 1, g, even, perHost)
			h.settle("")
			h.delGang("g")
			h.gang("g", 19, 0)
			hvCrew(h, "g", "m", 40, 1, g, even, perHost)
			h.settle(hvJoin(hvEvents("+", "m", 0, 19, func(i int) int {
				if i == 18 {
					return 36
				}
				return 4*(i/2) + i%2
			})))
			h.gangIs("g", 21, 19)
		}},
		// 5: with k members in r0, where 4 "tier=w" pods run, the region rule
		// wants k+2 or more in each other region, the zone rule allows at most
		// 2*floor(k/2)+2. So k is even, the total 5k+8, and 38 the most.
		{"zones in regions with different selectors: 38 of 40", func(h *hvH) {
			for i := range 40 {
				h.node(hvID("n", i), 10, "zone="+hvID("z", i/4)+",region="+hvID("r", i/8))
			}
			h.settle(hvJoin(hvPinned(h, "w", 4, 1, hvSame(7), hvL("app=o,tier=w"))))
			opts := []hvOpt{hvL("app=g,tier=w"), hvSpread("region", "tier=w", 2), even}
			h.gang("g", 39, 0)
			hvCrew(h, "g", "m", 40, 1, opts...)
			h.settle("")
			h.delGang("g")
			h.gang("g", 30, 0)
			hvCrew(h, "g", "m", 40, 1, opts...)
			h.settle(hvJoin(hvEvents("+", "m", 0, 38, func(i int) int {
				if i < 6 {
					return 4 * (i / 3)
				}
				return 8 + 4*((i-6)/4)
			})))
			h.gangIs("g", 2, 38)
		}},
		// 4, 5: as above for the zones, two each. The host rule then lets the
		// zones z10..z19 take one per host only, the others two on one host.
		{"hosts in zones beside nominated pods", func(h *hvH) {
			hvTwoAhead(h)
			h.gang("g", 40, 0)
			hvCrew(h, "g", "m", 40, 1, g, even, perHost)
			h.settle(hvJoin(hvEvents("+", "m", 0, 40, func(i int) int {
				if i < 20 {
					return 20 + i
				}
				return 2*((i-20)/2) + 1
			})))
		}},
		// 4, 5: 30 members need three in each of the 10 zones, on three hosts.
		// Of the second pods of a zone only the oldest can be put back.
		{"hosts in zones: evict 30 of 80", func(h *hvH) {
			hvGrid(h, 40, hvSame(2), hvPer(4))
			for i := range 80 {
				h.pod(hvID("o", i), 1)
			}
			h.settle(hvJoin(hvEvents("+", "o", 0, 80, func(i int) int { return i % 40 })))
			h.gang("g", 30, 1)
			hvCrew(h, "g", "m", 30, 1, g, even, hvSpread("host", "app=g", 2))
			freed := func(i int) int { return 4*(i/3) + 1 + i%3 }
			var evicted []string
			for i := range 30 {
				evicted = append(evicted, "-"+hvID("o", 40+freed(i))+":"+hvID("n", freed(i)))
			}
			h.settle(hvJoin(evicted, hvEvents("~", "m", 0, 30, freed), hvEvents("+", "m", 0, 30, freed)))
		}},
		// 4, 5: three hosts of zone z09 hold pods that cannot be evicted. They
		// stay empty, so a host takes one, z09 one, each other zone two: 19.
		{"hosts in zones: hopeless without all 77 candidates", func(h *hvH) {
			hvGrid(h, 40, hvSame(10), hvPer(4))
			high := hvPinned(h, "w", 3, 10, func(i int) int { return 37 + i }, hvPri(9))
			low := hvPinned(h, "l", 72, 5, func(i int) int { return i % 36 })
			idle := hvPinned(h, "i", 5, 0, hvSame(36))
			h.settle(hvJoin(high, low, idle))
			h.gang("g", 20, 1)
			hvCrew(h, "g", "m", 40, 1, g, even, perHost)
			h.settle("")
			h.gangIs("g", 40, 0)
		}},
		// 5: five zones but MinDomains 6, so a zone takes 7 minus its "app=g"
		// pods. Some host stays empty, so a host takes 2 minus its "tier=w"
		// pods, which leaves z01 two hosts: 4+4+7+7+7 = 29.
		{"MinDomains on zones, another selector on hosts: 29 of 40", func(h *hvH) {
			hvGrid(h, 40, hvSame(10), hvPer(8))
			x := hvPinned(h, "x", 4, 1, func(i int) int { return 7 + 8*(i/3) }, hvL("app=g"))
			taken := []int{0, 1, 8, 9, 10, 11, 12, 13}
			w := hvPinned(h, "w", 16, 1, func(i int) int { return taken[i/2] }, hvL("app=o,tier=w"))
			h.settle(hvJoin(x, w))
			h.gang("g", 25, 0)
			hvCrew(h, "g", "m", 40, 1, hvL("app=g,tier=w"),
				hvSpreadMin("zone", "app=g", 7, 6), hvSpread("host", "tier=w", 2))
			var nodes []int
			for _, host := range []struct{ node, members int }{
				{2, 2}, {3, 2}, {14, 2}, {16, 2}, {17, 2}, {18, 2}, {19, 1}, {24, 2}, {25, 2},
				{26, 2}, {27, 1}, {32, 2}, {33, 2}, {34, 2}, {35, 1}, {15, 2},
			} {
				nodes = append(nodes, slices.Repeat([]int{host.node}, host.members)...)
			}
			h.settle(hvJoin(hvEvents("+", "m", 0, 29, func(i int) int { return nodes[i] })))
			h.gangIs("g", 11, 29)
		}},
		// 5, 6: the cores of a and b can be put back, and surplus members while
		// every zone keeps a free node; the last ten of each stay out.
		{"two gangs lose ten surplus members each", func(h *hvH) {
			hvGrid(h, 40, hvSame(2), func(i int) int { return i % 10 })
			for _, low := range []string{"a", "b"} {
				h.gang(low, 20, 0)
				hvCrew(h, low, low, 40, 1, hvL("app="+low), hvSpread("host", "app="+low, 1))
				h.settle(hvJoin(hvEvents("+", low, 0, 40, func(i int) int { return i })))
			}
			h.gang("h", 10, 1)
			hvCrew(h, "h", "h", 40, 2, hvL("app=h"), hvSpread("zone", "app=h", 1), hvSpread("host", "app=h", 1))
			last := func(i int) int { return 30 + i }
			h.settle(hvJoin(hvEvents("-", "a", 30, 10, last), hvEvents("-", "b", 30, 10, last),
				hvEvents("~", "h", 0, 10, last), hvEvents("+", "h", 0, 10, last)))
			h.gangIs("a", 0, 30)
			h.gangIs("b", 0, 30)
			h.gangIs("h", 30, 10)
		}},
	}
}

// --- random large instances ---

type hvBigGang struct{ minMember, members int }

// hvBigInstance builds a random cluster of the third tier: nodes, running pods
// and a gang of alike pending members. The same seed gives the same calls.
func hvBigInstance(h *hvH, seed uint64) hvBigGang {
	r := rand.New(rand.NewPCG(seed, 15))
	percent := func(n int) bool { return r.IntN(100) < n }
	one := func(s ...string) string { return s[r.IntN(len(s))] }
	nodes := 20 + r.IntN(21)
	zones := 3 + r.IntN(nodes/2)
	regions := 2 + r.IntN(3)
	// Half of the gangs have two constraints: hosts within zones, zones within
	// regions, hosts within regions or one key twice.
	keys := []string{one("zone", "zone", "zone", "host")}
	if percent(50) {
		keys = [][]string{{"zone", "host"}, {"region", "zone"}, {"region", "host"}, {"zone", "zone"}}[r.IntN(4)]
	}
	hosts := slices.Contains(keys, "host")
	var open []int // nodes that running pods can be put on
	free := make([]int, nodes)
	for i := range nodes {
		labels := ""
		// Hosts only nest if every node has a zone and a region.
		if zone := r.IntN(zones); hosts || percent(97) {
			labels = "zone=" + hvID("z", zone) + ",region=" + hvID("r", zone%regions)
		}
		if percent(30) {
			labels += ",disk=ssd"
		}
		free[i] = 1 + r.IntN(8)
		n := hvN(hvID("n", i), free[i], labels)
		switch {
		case percent(6):
			n = hvCordoned(n)
		case percent(4):
			n = hvTainted(n)
		default:
			open = append(open, i)
		}
		h.add(n)
	}
	for i := range r.IntN(61) {
		node, cpu := open[r.IntN(len(open))], r.IntN(3)
		if cpu > free[node] {
			cpu = 0
		}
		free[node] -= cpu
		opts := []hvOpt{hvOn1(hvID("n", node)), hvL("app=" + one("g", "g", "g", "o", "o") + one("", "", ",tier=w"))}
		if percent(4) {
			opts = append(opts, hvAnti(one("zone", "host"), "app=g"))
		}
		h.pod(hvID("o", i), cpu, opts...)
	}
	h.s.Settle()
	gang := hvBigGang{members: 20 + r.IntN(21)}
	gang.minMember = 1 + r.IntN(gang.members)
	cpu := 1 + r.IntN(4)/3
	opts := []hvOpt{hvL("app=g,tier=w")}
	if percent(8) {
		opts = append(opts, hvSel("disk=ssd"))
	}
	if percent(10) {
		opts = append(opts, hvTol)
	}
	if percent(5) {
		opts = append(opts, hvAnti("zone", "app=o"))
	}
	if percent(92) {
		for _, key := range keys {
			selector, minDomains := one("app=g", "app=g", "app=g", "app=g", "tier=w", "app=o"), 0
			if percent(20) {
				minDomains = 1 + r.IntN(zones+3)
			}
			opts = append(opts, hvSpreadMin(key, selector, 1+r.IntN(4), minDomains))
		}
	}
	h.gang("g", gang.minMember, 0)
	hvCrew(h, "g", "m", gang.members, cpu, opts...)
	return gang
}

// hvBigCheck settles one instance and judges the result: the number of members
// placed, and the validity of the final state under section 3, rule by rule.
func hvBigCheck(h *hvH, seed uint64, want int) {
	model := hvNewModel()
	reference := &hvH{s: model, prios: map[string]int{}}
	hvBigInstance(reference, seed)
	gang := hvBigInstance(h, seed)
	var places []hvPlace
	seen := map[string]bool{}
	for _, e := range h.s.Settle() {
		p := model.pod(e.Pod)
		if e.Kind != berth.Bound || p == nil || p.gang == nil || p.phase != berth.Pending || seen[e.Pod] {
			h.failf("instance %d: unexpected event %+v", seed, e)
		}
		seen[e.Pod] = true
		places = append(places, hvPlace{p, e.Node})
	}
	if len(places) != want {
		h.failf("instance %d: %d of %d members placed (MinMember %d), want %d",
			seed, len(places), gang.members, gang.minMember, want)
	}
	if broken := model.valid(model.world(nil), places); broken != "" {
		h.failf("instance %d: the placement breaks the %s rule", seed, broken)
	}
	h.gangIs("g", gang.members-want, want)
}

// hvBigPlaced is the number of members placed in the instances 0, 1, ..,
// computed with the large-scale model.
var hvBigPlaced = []int{
	0, 0, 0, 0, 17, 5, 39, 39, 29, 18, 0, 13, 10, 0, 28, 33, 30, 0, 0, 33,
	31, 30, 0, 0, 0, 22, 20, 0, 22, 24, 24, 0, 0, 33, 0, 21, 38, 0, 0, 21,
	0, 25, 38, 0, 0, 0, 31, 23, 0, 20, 3, 32, 0, 0, 22, 0, 16, 20, 35, 23,
	19, 0, 22, 0, 32, 0, 0, 20, 0, 0, 0, 0, 0, 32, 22, 0, 28, 26, 23, 0,
	0, 23, 26, 0, 0, 24, 39, 19, 0, 0, 0, 0, 0, 25, 24, 0, 16, 22, 22, 0,
	35, 0, 21, 0, 0, 0, 0, 0, 0, 0, 23, 3, 0, 26, 36, 0, 9, 0, 12, 0,
	31, 33, 19, 27, 12, 37, 0, 0, 0, 21, 0, 36, 32, 34, 8, 28, 35, 0, 0, 22,
	0, 37, 34, 0, 0, 34, 31, 0, 0, 8, 15, 21, 37, 0, 35, 36, 25, 27, 20, 31,
	0, 21, 30, 0, 6, 0, 31, 0, 26, 0, 21, 24, 37, 0, 28, 25, 0, 29, 16, 35,
	40, 0, 22, 30, 20, 19, 18, 27, 15, 14, 27, 0, 0, 13, 0, 22, 12, 22, 32, 29,
}

func TestHidden15Sizes(t *testing.T) {
	cases := append(hvSmallSizes(), hvLargeSizes()...)
	failed := make([]string, len(cases))
	two := make(chan struct{}, 2) // cases that run at the same time
	var wg sync.WaitGroup
	for i, c := range cases {
		two <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-two }()
			if msg := hvTry(c.run, hvCluster, 20*time.Second); msg != "" {
				failed[i] = "- " + c.name + ": " + msg
			}
		}()
	}
	wg.Wait()
	// Once one of the cases has failed, the random part adds nothing. It ends
	// early rather than fail a slow cluster that keeps within the contract.
	failed = slices.DeleteFunc(failed, func(s string) bool { return s == "" })
	for seed, start := 0, time.Now(); len(failed) == 0 && seed < len(hvBigPlaced) && time.Since(start) < 30*time.Second; seed++ {
		check := func(h *hvH) { hvBigCheck(h, uint64(seed), hvBigPlaced[seed]) }
		if msg := hvTry(check, hvCluster, 20*time.Second); msg != "" {
			failed = append(failed, "- random large instances: "+msg)
		}
	}
	if len(failed) > 0 {
		t.Errorf("%d size cases failed:\n%s", len(failed), strings.Join(failed, "\n"))
	}
}
