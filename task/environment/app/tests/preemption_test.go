package tests

import (
	"testing"

	"berth"
)

func ranked(name string, cpu, priority int) berth.Pod {
	p := pod(name, "x", cpu)
	p.Priority = priority
	return p
}

func TestPreemptionMakesRoomAndThenBinds(t *testing.T) {
	c := cluster(t, node("a", 4, 9))
	create(t, c, ranked("low", 4, 1))
	settle(t, c, bound("low", "a"))

	create(t, c, ranked("high", 4, 9))
	settle(t, c, evicted("low", "a"), nominated("high", "a"), bound("high", "a"))
	wantGone(t, c, "low")
}

func TestPreemptionSparesAsMuchAsItCan(t *testing.T) {
	c := cluster(t, node("a", 6, 9))
	create(t, c, ranked("three", 3, 1), ranked("two", 2, 1), ranked("one", 1, 2))
	settle(t, c, bound("one", "a"), bound("three", "a"), bound("two", "a"))

	create(t, c, ranked("high", 2, 9))
	// one is spared first for its priority, then three for its age.
	settle(t, c, evicted("two", "a"), nominated("high", "a"), bound("high", "a"))
}

func TestPreemptionNeverTouchesEqualPriority(t *testing.T) {
	c := cluster(t, node("a", 4, 9))
	create(t, c, ranked("first", 4, 5))
	settle(t, c, bound("first", "a"))
	create(t, c, ranked("second", 4, 5))
	settle(t, c)
}

func TestPreemptionEvictsNothingIfItCannotHelp(t *testing.T) {
	c := cluster(t, node("a", 4, 9))
	create(t, c, ranked("low", 4, 1))
	settle(t, c, bound("low", "a"))
	create(t, c, ranked("huge", 5, 9))
	settle(t, c)
	wantPod(t, c, berth.PodInfo{Name: "low", Phase: berth.Running, Node: "a"})
}

func TestVictimsAreReportedInOrderOfCreation(t *testing.T) {
	c := cluster(t, node("a", 4, 9))
	create(t, c, ranked("older", 2, 1), ranked("newer", 2, 2))
	settle(t, c, bound("newer", "a"), bound("older", "a"))
	create(t, c, ranked("high", 4, 9))
	settle(t, c,
		evicted("older", "a"), evicted("newer", "a"), nominated("high", "a"), bound("high", "a"))
}

func TestPreemptionRemovesAPodThatRepels(t *testing.T) {
	c := cluster(t, node("a", 9, 9))
	low := ranked("low", 1, 1)
	low.AntiAffinity = []berth.Term{term("web", "host")}
	create(t, c, low)
	settle(t, c, bound("low", "a"))

	web := pod("web", "web", 1)
	web.Priority = 5
	create(t, c, web)
	settle(t, c, evicted("low", "a"), nominated("web", "a"), bound("web", "a"))
}

func TestPreemptionKeepsThePodThatAttracts(t *testing.T) {
	c := cluster(t, node("a", 4, 9))
	db := ranked("db", 1, 20)
	db.Labels["app"] = "db"
	create(t, c, db, ranked("filler", 3, 2))
	settle(t, c, bound("db", "a"), bound("filler", "a"))

	web := ranked("web", 3, 9)
	web.Affinity = []berth.Term{term("db", "host")}
	create(t, c, web)
	settle(t, c, evicted("filler", "a"), nominated("web", "a"), bound("web", "a"))
}

// Eviction is possible only if the pod would fit with every pod of lower
// priority gone, even one that it would in the end not have to evict.
func TestNoEvictionIfAffinityRestsOnALowerPriorityPod(t *testing.T) {
	c := cluster(t, node("a", 4, 9))
	db := ranked("db", 1, 1)
	db.Labels["app"] = "db"
	create(t, c, db, ranked("filler", 3, 2))
	settle(t, c, bound("filler", "a"), bound("db", "a"))

	web := ranked("web", 3, 9)
	web.Affinity = []berth.Term{term("db", "host")}
	create(t, c, web)
	settle(t, c)
}

func TestEvictionIsNotRepeatedWhileVictimsTerminate(t *testing.T) {
	c := cluster(t, node("a", 4, 9), node("b", 3, 9))
	one := ranked("one", 4, 1)
	one.Grace = 5
	two := ranked("two", 3, 1)
	two.Grace = 5
	create(t, c, one, two)
	settle(t, c, bound("one", "a"), bound("two", "b"))

	create(t, c, ranked("high", 3, 9))
	// two, the younger one, is the victim: with one back in place b can still take high.
	settle(t, c, evicted("two", "b"), nominated("high", "b"))
	settle(t, c)
	must(t, c.Advance(4))
	settle(t, c)
	must(t, c.Advance(1))
	settle(t, c, bound("high", "b"))
}
