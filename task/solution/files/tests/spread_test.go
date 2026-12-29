package tests

import (
	"testing"

	"berth"
)

// spread is a constraint over zones for the pods labelled app=app.
func spread(app string, skew int) berth.Spread {
	return berth.Spread{Selector: map[string]string{"app": app}, TopologyKey: "zone", MaxSkew: skew}
}

// web returns a pod labelled app=web that spreads such pods over the zones.
func web(name string) berth.Pod {
	p := pod(name, "web", 1)
	p.Spread = []berth.Spread{spread("web", 1)}
	return p
}

// pinned returns a pod that only the named node will do for.
func pinned(name, app, host string, cpu int) berth.Pod {
	p := pod(name, app, cpu)
	p.NodeSelector = map[string]string{"host": host}
	return p
}

func closed(n berth.Node) berth.Node {
	n.Taints = []string{"closed"}
	return n
}

func TestSpreadKeepsTheZonesBalanced(t *testing.T) {
	c := cluster(t, zoned("a", "east", 10), zoned("b", "west", 4))
	create(t, c, web("p1"), web("p2"), web("p3"), web("p4"))
	settle(t, c, bound("p1", "a"), bound("p2", "b"), bound("p3", "a"), bound("p4", "b"))
}

func TestSpreadAllowsTheGivenSkew(t *testing.T) {
	c := cluster(t, zoned("a", "east", 10), zoned("b", "west", 4))
	var pods []berth.Pod
	for _, name := range []string{"p1", "p2", "p3", "p4"} {
		p := web(name)
		p.Spread = []berth.Spread{spread("web", 2)}
		pods = append(pods, p)
	}
	create(t, c, pods...)
	settle(t, c, bound("p1", "a"), bound("p2", "a"), bound("p3", "b"), bound("p4", "a"))
}

func TestSpreadCountsEligibleNodesOnly(t *testing.T) {
	ssd := func(n berth.Node) berth.Node {
		n.Labels["disk"] = "ssd"
		return n
	}
	c := cluster(t,
		ssd(zoned("a", "east", 8)), zoned("b", "east", 8),
		ssd(zoned("c", "west", 4)), zoned("d", "north", 8))
	create(t, c, pinned("old1", "web", "b", 1), pinned("old2", "web", "b", 1))
	settle(t, c, bound("old1", "b"), bound("old2", "b"))

	// For pods that need an ssd, b counts for nothing and north is no domain.
	var pods []berth.Pod
	for _, name := range []string{"p1", "p2", "p3"} {
		p := web(name)
		p.NodeSelector = map[string]string{"disk": "ssd"}
		pods = append(pods, p)
	}
	create(t, c, pods...)
	settle(t, c, bound("p1", "a"), bound("p2", "c"), bound("p3", "a"))
}

func TestCordonedAndTaintedNodesStillFormDomains(t *testing.T) {
	cordoned := zoned("b", "west", 9)
	cordoned.Cordoned = true
	c := cluster(t, zoned("a", "east", 9), cordoned, closed(zoned("c", "north", 9)))
	create(t, c, web("p1"), web("p2"))
	settle(t, c, bound("p1", "a"))

	must(t, c.UpdateNode(zoned("b", "west", 9)))
	settle(t, c, bound("p2", "b"))
}

func TestCordonedNodeAloneHoldsTheMinimumAtZero(t *testing.T) {
	cordoned := zoned("b", "west", 9)
	cordoned.Cordoned = true
	c := cluster(t, zoned("a", "east", 9), cordoned)
	create(t, c, web("p1"), web("p2"))
	settle(t, c, bound("p1", "a"))
}

func TestSpreadNeedsTheTopologyKey(t *testing.T) {
	c := cluster(t, node("a", 9, 9), zoned("b", "east", 2))
	create(t, c, web("p1"), web("p2"))
	settle(t, c, bound("p1", "b"), bound("p2", "b"))
}

func TestMinDomainsHoldsTheMinimumAtZero(t *testing.T) {
	c := cluster(t, zoned("a", "east", 9), zoned("b", "west", 9))
	var pods []berth.Pod
	for _, name := range []string{"p1", "p2", "p3"} {
		p := web(name)
		p.Spread[0].MinDomains = 3
		pods = append(pods, p)
	}
	create(t, c, pods...)
	settle(t, c, bound("p1", "a"), bound("p2", "b"))

	must(t, c.AddNode(zoned("c", "north", 9)))
	settle(t, c, bound("p3", "c"))
}

func TestSpreadIgnoresTerminatingPods(t *testing.T) {
	c := cluster(t, zoned("a", "east", 10), zoned("b", "west", 4))
	old1, old2 := pinned("old1", "web", "a", 1), pinned("old2", "web", "a", 1)
	old1.Grace, old2.Grace = 5, 5
	create(t, c, old1, old2)
	settle(t, c, bound("old1", "a"), bound("old2", "a"))
	must(t, c.DeletePod("old1"))
	must(t, c.DeletePod("old2"))

	create(t, c, web("p"))
	settle(t, c, bound("p", "a"))
}

func TestPodOfAnotherZoneLetsAWaitingPodIn(t *testing.T) {
	c := cluster(t, zoned("a", "east", 9), closed(zoned("b", "west", 9)))
	create(t, c, pinned("old", "web", "a", 1))
	settle(t, c, bound("old", "a"))
	create(t, c, web("waiting"))
	settle(t, c)

	other := pinned("other", "web", "b", 1)
	other.Tolerations = []string{"closed"}
	create(t, c, other)
	settle(t, c, bound("other", "b"), bound("waiting", "a"))
}

func TestEndingAPodLetsAWaitingPodIn(t *testing.T) {
	c := cluster(t, zoned("a", "east", 9), closed(zoned("b", "west", 9)))
	old := pinned("old", "web", "a", 1)
	old.Grace = 5
	create(t, c, old)
	settle(t, c, bound("old", "a"))
	create(t, c, web("waiting"))
	settle(t, c)

	must(t, c.DeletePod("old"))
	settle(t, c, bound("waiting", "a"))
}

func TestDomainDisappearsWithItsLastNode(t *testing.T) {
	c := cluster(t, zoned("a", "east", 9), closed(zoned("b", "west", 9)))
	create(t, c, pinned("old", "web", "a", 1))
	settle(t, c, bound("old", "a"))
	create(t, c, web("waiting"))
	settle(t, c)

	// The node is empty, but it was what held the minimum at zero.
	must(t, c.RemoveNode("b"))
	settle(t, c, bound("waiting", "a"))
}

func TestPodOutsideItsOwnSelectorIsNotCounted(t *testing.T) {
	c := cluster(t, zoned("a", "east", 9), zoned("b", "west", 4))
	create(t, c, pinned("old", "web", "a", 1))
	settle(t, c, bound("old", "a"))

	batch := pod("batch", "batch", 1)
	batch.Spread = []berth.Spread{spread("web", 1)}
	create(t, c, batch)
	settle(t, c, bound("batch", "a"))
}

func TestSpreadConstraintsAreCopied(t *testing.T) {
	c := cluster(t, zoned("a", "east", 9), zoned("b", "west", 4))
	create(t, c, pinned("old", "web", "a", 1))
	settle(t, c, bound("old", "a"))

	p := web("p")
	create(t, c, p)
	p.Spread[0].Selector["app"] = "none"
	p.Spread[0].MaxSkew = 9
	settle(t, c, bound("p", "b"))
}

func TestEvictionMakesRoomWhereSpreadAllows(t *testing.T) {
	c := cluster(t, zoned("a", "east", 4), zoned("b", "west", 4))
	old := pinned("old", "web", "a", 1)
	old.Priority = 5
	filler := pinned("filler", "filler", "b", 4)
	filler.Priority = 1
	create(t, c, old, filler)
	settle(t, c, bound("old", "a"), bound("filler", "b"))

	high := web("high")
	high.CPU, high.Priority = 2, 9
	create(t, c, high)
	settle(t, c, evicted("filler", "b"), nominated("high", "b"), bound("high", "b"))
}

func TestSpreadTakesNominatedPodsIntoAccount(t *testing.T) {
	c := cluster(t, zoned("a", "east", 4), zoned("b", "west", 4))
	low := pinned("low", "low", "a", 4)
	low.Grace, low.Priority = 5, 1
	create(t, c, low)
	settle(t, c, bound("low", "a"))
	high := pinned("high", "web", "a", 4)
	high.Priority = 9
	create(t, c, high)
	settle(t, c, evicted("low", "a"), nominated("high", "a"))

	// c is in the east and ranks first, but high is expected there.
	must(t, c.AddNode(zoned("c", "east", 10)))
	create(t, c, web("follower"))
	settle(t, c, bound("follower", "b"))
}

func TestEndOfANominationLetsASpreadPodIn(t *testing.T) {
	c := cluster(t, closed(zoned("a", "east", 8)), closed(zoned("b", "west", 8)), zoned("c", "east", 8))
	low := pinned("low", "low", "a", 6)
	low.Grace, low.Priority, low.Tolerations = 5, 1, []string{"closed"}
	create(t, c, low)
	settle(t, c, bound("low", "a"))
	high := pinned("high", "web", "a", 3)
	high.Priority, high.Tolerations = 9, []string{"closed"}
	create(t, c, high)
	settle(t, c, evicted("low", "a"), nominated("high", "a"))

	// The reserved pod makes the east the fuller zone.
	create(t, c, web("waiting"))
	settle(t, c)

	must(t, c.DeletePod("high"))
	settle(t, c, bound("waiting", "c"))
}

func TestCordonedZoneStillCountsAsADomain(t *testing.T) {
	cordoned := zoned("b", "west", 9)
	cordoned.Cordoned = true
	c := cluster(t, zoned("a", "east", 9), cordoned)
	create(t, c, web("p1"), web("p2"))
	settle(t, c, bound("p1", "a"))
	wantPod(t, c, berth.PodInfo{Name: "p2", Phase: berth.Pending})
}
