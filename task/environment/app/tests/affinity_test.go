package tests

import (
	"testing"

	"berth"
)

func TestAffinityFollowsTheMatchingPodThroughItsDomain(t *testing.T) {
	c := cluster(t, zoned("a", "east", 4), zoned("b", "west", 9), zoned("c", "east", 6))
	db := pod("db", "db", 1)
	db.NodeSelector = map[string]string{"host": "a"}
	web := pod("web", "web", 1)
	web.Affinity = []berth.Term{term("db", "zone")}
	create(t, c, web, db)
	// web is first in line but has to wait for db.
	settle(t, c, bound("db", "a"), bound("web", "c"))
}

func TestFirstPodOfAGroupNeedsOnlyMatchItself(t *testing.T) {
	c := cluster(t, zoned("a", "east", 4), zoned("b", "west", 9))
	var pods []berth.Pod
	for _, name := range []string{"p", "q"} {
		p := pod(name, "ring", 4)
		p.Affinity = []berth.Term{term("ring", "zone")}
		pods = append(pods, p)
	}
	create(t, c, pods...)
	settle(t, c, bound("p", "b"), bound("q", "b"))
}

func TestAffinityNeedsTheTopologyKey(t *testing.T) {
	c := cluster(t, node("a", 4, 4))
	p := pod("p", "ring", 1)
	p.Affinity = []berth.Term{term("ring", "zone")}
	create(t, c, p)
	settle(t, c)
	must(t, c.UpdateNode(zoned("a", "east", 4)))
	settle(t, c, bound("p", "a"))
}

func TestTerminatingPodNoLongerAttracts(t *testing.T) {
	c := cluster(t, zoned("a", "east", 4), zoned("b", "west", 9))
	first := pod("first", "ring", 1)
	first.Grace = 5
	first.NodeSelector = map[string]string{"host": "a"}
	create(t, c, first)
	settle(t, c, bound("first", "a"))

	next := pod("next", "ring", 1)
	next.Affinity = []berth.Term{term("ring", "zone")}
	next.NodeSelector = map[string]string{"host": "b"}
	create(t, c, next)
	settle(t, c)

	// With no running match left, next may start a group of its own.
	must(t, c.DeletePod("first"))
	settle(t, c, bound("next", "b"))
}

func TestAntiAffinityKeepsPodsApart(t *testing.T) {
	c := cluster(t, node("a", 9, 9), node("b", 4, 9))
	var pods []berth.Pod
	for _, name := range []string{"p", "q", "r"} {
		p := pod(name, "web", 1)
		p.AntiAffinity = []berth.Term{term("web", "host")}
		pods = append(pods, p)
	}
	create(t, c, pods...)
	settle(t, c, bound("p", "a"), bound("q", "b"))

	must(t, c.AddNode(node("c", 1, 9)))
	settle(t, c, bound("r", "c"))
}

func TestAntiAffinityIsSymmetric(t *testing.T) {
	c := cluster(t, zoned("a", "east", 9), zoned("b", "east", 4), zoned("c", "west", 2))
	loner := pod("loner", "solo", 1)
	loner.AntiAffinity = []berth.Term{term("web", "zone")}
	create(t, c, loner, pod("web", "web", 1))
	settle(t, c, bound("loner", "a"), bound("web", "c"))
}

func TestTerminatingPodStillRepels(t *testing.T) {
	c := cluster(t, node("a", 9, 9))
	old := pod("old", "solo", 1)
	old.Grace = 3
	old.AntiAffinity = []berth.Term{term("web", "host")}
	create(t, c, old)
	settle(t, c, bound("old", "a"))
	must(t, c.DeletePod("old"))

	create(t, c, pod("web", "web", 1))
	settle(t, c)
	must(t, c.Advance(2))
	settle(t, c)
	must(t, c.Advance(1))
	settle(t, c, bound("web", "a"))
}

func TestRemovingANodeLiftsAntiAffinityInItsZone(t *testing.T) {
	c := cluster(t, zoned("a", "east", 9), zoned("b", "east", 4))
	first := pod("first", "web", 1)
	second := pod("second", "web", 1)
	second.AntiAffinity = []berth.Term{term("web", "zone")}
	create(t, c, first, second)
	settle(t, c, bound("first", "a"))

	must(t, c.RemoveNode("a"))
	settle(t, c, bound("second", "b"))
}

func TestEmptySelectorMatchesEveryPod(t *testing.T) {
	c := cluster(t, node("a", 9, 9), node("b", 4, 9))
	create(t, c, pod("p", "x", 1))
	loner := pod("q", "y", 1)
	loner.AntiAffinity = []berth.Term{{TopologyKey: "host"}}
	create(t, c, loner)
	settle(t, c, bound("p", "a"), bound("q", "b"))
}

func TestSelectorNeedsAllItsPairs(t *testing.T) {
	c := cluster(t, node("a", 9, 9), node("b", 4, 9))
	partial := pod("partial", "db", 1)
	partial.NodeSelector = map[string]string{"host": "a"}
	whole := pod("whole", "db", 1)
	whole.Labels["tier"] = "gold"
	whole.NodeSelector = map[string]string{"host": "b"}
	web := pod("web", "web", 1)
	web.Affinity = []berth.Term{{
		Selector:    map[string]string{"app": "db", "tier": "gold"},
		TopologyKey: "host",
	}}
	create(t, c, partial, whole, web)
	settle(t, c, bound("partial", "a"), bound("whole", "b"), bound("web", "b"))
}
