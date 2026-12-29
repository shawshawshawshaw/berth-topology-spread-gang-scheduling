package tests

import (
	"testing"

	"berth"
)

// waiting returns a cluster in which "high" is nominated to node a and waits
// for "low" to be gone.
func waiting(t *testing.T) *berth.Cluster {
	t.Helper()
	c := cluster(t, node("a", 4, 9))
	low := ranked("low", 3, 1)
	low.Grace = 5
	create(t, c, low)
	settle(t, c, bound("low", "a"))
	create(t, c, ranked("high", 3, 9))
	settle(t, c, evicted("low", "a"), nominated("high", "a"))
	wantPod(t, c, berth.PodInfo{Name: "high", Phase: berth.Pending, Nominated: "a"})
	return c
}

func TestNominationReservesTheRoom(t *testing.T) {
	c := waiting(t)
	// One CPU is free, but with high in place the node would be overfull.
	create(t, c, ranked("small", 1, 0))
	settle(t, c)
	must(t, c.Advance(5))
	settle(t, c, bound("high", "a"), bound("small", "a"))
}

func TestNominationDoesNotHoldBackPodsAhead(t *testing.T) {
	c := waiting(t)
	create(t, c, ranked("higher", 1, 10))
	settle(t, c, bound("higher", "a"))
}

func TestNominationEndsWithItsPod(t *testing.T) {
	c := waiting(t)
	create(t, c, ranked("small", 1, 0))
	settle(t, c)
	must(t, c.DeletePod("high"))
	settle(t, c, bound("small", "a"))
}

func TestNominationEndsWithItsNode(t *testing.T) {
	c := waiting(t)
	must(t, c.RemoveNode("a"))
	wantPod(t, c, berth.PodInfo{Name: "high", Phase: berth.Pending})
	settle(t, c)
}

func TestNominationSurvivesANodeUpdate(t *testing.T) {
	c := waiting(t)
	cordoned := node("a", 4, 9)
	cordoned.Cordoned = true
	must(t, c.UpdateNode(cordoned))
	settle(t, c)
	wantPod(t, c, berth.PodInfo{Name: "high", Phase: berth.Pending, Nominated: "a"})

	// Once the victim is gone and there is still no room, the nomination ends.
	must(t, c.Advance(5))
	settle(t, c)
	wantPod(t, c, berth.PodInfo{Name: "high", Phase: berth.Pending})
}

func TestNominatedPodMayBindElsewhere(t *testing.T) {
	c := waiting(t)
	must(t, c.AddNode(node("b", 3, 9)))
	settle(t, c, bound("high", "b"))
	create(t, c, ranked("small", 1, 0))
	settle(t, c, bound("small", "a"))
}

func TestVictimIsNotMistakenForANewPodWithItsName(t *testing.T) {
	c := waiting(t)
	cordoned := node("a", 4, 9)
	cordoned.Cordoned = true
	must(t, c.UpdateNode(cordoned))
	must(t, c.Advance(5))
	create(t, c, ranked("low", 1, 0))
	must(t, c.UpdateNode(node("a", 4, 9)))
	settle(t, c, bound("high", "a"), bound("low", "a"))
}

func TestEndOfANominationLetsAGroupStartElsewhere(t *testing.T) {
	c := cluster(t, zoned("a", "east", 4), zoned("b", "west", 1))
	low := ranked("low", 4, 1)
	low.Grace = 5
	create(t, c, low)
	settle(t, c, bound("low", "a"))

	first := pod("first", "ring", 4)
	first.Priority = 9
	first.NodeSelector = map[string]string{"host": "a"}
	create(t, c, first)
	settle(t, c, evicted("low", "a"), nominated("first", "a"))

	// The reserved pod matches the affinity of next, but sits in another zone.
	next := pod("next", "ring", 1)
	next.Affinity = []berth.Term{term("ring", "zone")}
	next.NodeSelector = map[string]string{"host": "b"}
	create(t, c, next)
	settle(t, c)

	must(t, c.DeletePod("first"))
	settle(t, c, bound("next", "b"))
}
