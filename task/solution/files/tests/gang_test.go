package tests

import (
	"testing"
	"time"

	"berth"
)

func newGang(t *testing.T, c *berth.Cluster, name string, minMember, priority int) {
	t.Helper()
	must(t, c.CreateGang(berth.Gang{Name: name, MinMember: minMember, Priority: priority}))
}

// member returns a pod of the gang with the label app=gang.
func member(name, gang string, cpu int) berth.Pod {
	p := pod(name, gang, cpu)
	p.Gang = gang
	return p
}

func wantGang(t *testing.T, c *berth.Cluster, name string, pending, running int) {
	t.Helper()
	want := berth.GangInfo{Name: name, Pending: pending, Running: running}
	got, ok := c.Gang(name)
	if !ok || got != want {
		t.Fatalf("Gang(%q) = %+v, %v; want %+v", name, got, ok, want)
	}
}

func TestGangStartsAllOrNothing(t *testing.T) {
	c := cluster(t, node("a", 2, 9), node("b", 2, 9))
	newGang(t, c, "g", 3, 0)
	create(t, c, member("g1", "g", 2), member("g2", "g", 2), member("g3", "g", 2))
	settle(t, c)

	must(t, c.AddNode(node("c", 2, 9)))
	settle(t, c, bound("g1", "a"), bound("g2", "b"), bound("g3", "c"))
}

func TestIncompleteGangWaits(t *testing.T) {
	c := cluster(t, node("a", 9, 9))
	newGang(t, c, "g", 3, 0)
	create(t, c, member("g1", "g", 1), member("g2", "g", 1))
	settle(t, c)
	wantGang(t, c, "g", 2, 0)

	create(t, c, member("g3", "g", 1))
	settle(t, c, bound("g1", "a"), bound("g2", "a"), bound("g3", "a"))
	wantGang(t, c, "g", 0, 3)
}

func TestRankingIsMadeOnceForAGang(t *testing.T) {
	c := cluster(t, node("a", 10, 9), node("b", 8, 9))
	newGang(t, c, "g", 3, 0)
	create(t, c, member("g1", "g", 4), member("g2", "g", 4), member("g3", "g", 4))
	settle(t, c, bound("g1", "a"), bound("g2", "a"), bound("g3", "b"))
}

func TestMoreMembersBeatBetterNodes(t *testing.T) {
	c := cluster(t, node("a", 4, 9), node("b", 3, 9))
	newGang(t, c, "g", 1, 0)
	second := member("g2", "g", 4)
	second.NodeSelector = map[string]string{"host": "a"}
	create(t, c, member("g1", "g", 1), second)
	settle(t, c, bound("g1", "b"), bound("g2", "a"))
}

func TestGangTakesAsManyAsFitAndTheRestLater(t *testing.T) {
	c := cluster(t, node("a", 2, 9), node("b", 2, 9))
	newGang(t, c, "g", 1, 0)
	create(t, c, member("g1", "g", 2), member("g2", "g", 2), member("g3", "g", 2))
	settle(t, c, bound("g1", "a"), bound("g2", "b"))
	wantGang(t, c, "g", 1, 2)

	must(t, c.AddNode(node("c", 2, 9)))
	settle(t, c, bound("g3", "c"))
}

func TestRunningMembersReduceTheNeed(t *testing.T) {
	c := cluster(t, node("a", 2, 9), node("b", 2, 9), node("c", 2, 9))
	newGang(t, c, "g", 3, 0)
	create(t, c, member("g1", "g", 2), member("g2", "g", 2), member("g3", "g", 2))
	settle(t, c, bound("g1", "a"), bound("g2", "b"), bound("g3", "c"))

	// With one member running, two more have to start together.
	must(t, c.DeletePod("g1"))
	must(t, c.DeletePod("g2"))
	cordoned := node("b", 2, 9)
	cordoned.Cordoned = true
	must(t, c.UpdateNode(cordoned))
	create(t, c, member("g4", "g", 2), member("g5", "g", 2))
	settle(t, c)

	must(t, c.UpdateNode(node("b", 2, 9)))
	settle(t, c, bound("g4", "a"), bound("g5", "b"))
}

func TestAffinityCanBeMetByALaterMember(t *testing.T) {
	c := cluster(t, zoned("a", "east", 9), zoned("b", "west", 4))
	newGang(t, c, "g", 2, 0)
	first := member("g1", "g", 1)
	first.Affinity = []berth.Term{term("db", "zone")}
	second := member("g2", "g", 1)
	second.Labels["app"] = "db"
	second.NodeSelector = map[string]string{"host": "b"}
	create(t, c, first, second)
	settle(t, c, bound("g1", "b"), bound("g2", "b"))
}

func TestOwnAffinityIsNotEnoughBesideAnotherMatchingMember(t *testing.T) {
	c := cluster(t, zoned("a", "east", 9), zoned("b", "west", 4))
	newGang(t, c, "g", 2, 0)
	first := member("g1", "g", 1)
	first.Affinity = []berth.Term{term("g", "zone")}
	second := member("g2", "g", 1)
	second.NodeSelector = map[string]string{"host": "b"}
	create(t, c, first, second)
	settle(t, c, bound("g1", "b"), bound("g2", "b"))
}

func TestMembersKeepApart(t *testing.T) {
	c := cluster(t, node("a", 9, 9), node("b", 5, 9))
	newGang(t, c, "g", 3, 0)
	var pods []berth.Pod
	for _, name := range []string{"g1", "g2", "g3"} {
		p := member(name, "g", 1)
		p.AntiAffinity = []berth.Term{term("g", "host")}
		pods = append(pods, p)
	}
	create(t, c, pods...)
	settle(t, c)

	must(t, c.AddNode(node("c", 1, 9)))
	settle(t, c, bound("g1", "a"), bound("g2", "b"), bound("g3", "c"))
}

func TestSpreadIsJudgedWithAllMembersInPlace(t *testing.T) {
	c := cluster(t, zoned("a", "east", 9), zoned("b", "west", 4))
	newGang(t, c, "g", 4, 0)
	var pods []berth.Pod
	for _, name := range []string{"g1", "g2", "g3", "g4"} {
		p := member(name, "g", 1)
		p.Spread = []berth.Spread{spread("g", 1)}
		pods = append(pods, p)
	}
	create(t, c, pods...)
	// g2 next to g1 is only right once g3 and g4 are in the other zone.
	settle(t, c, bound("g1", "a"), bound("g2", "a"), bound("g3", "b"), bound("g4", "b"))
}

func TestGangEvictsToReachItsMinimum(t *testing.T) {
	c := cluster(t, node("a", 4, 9), node("b", 4, 9))
	create(t, c, ranked("low1", 4, 1), ranked("low2", 4, 1))
	settle(t, c, bound("low1", "a"), bound("low2", "b"))

	newGang(t, c, "g", 2, 9)
	first, second := member("g1", "g", 4), member("g2", "g", 4)
	first.Priority, second.Priority = 9, 9
	create(t, c, first, second)
	settle(t, c,
		evicted("low1", "a"), evicted("low2", "b"),
		nominated("g1", "a"), nominated("g2", "b"),
		bound("g1", "a"), bound("g2", "b"))
}

func TestGangDoesNotEvictOnceItsMinimumRuns(t *testing.T) {
	c := cluster(t, node("a", 4, 9), node("b", 4, 9))
	low := pinned("low", "x", "b", 4)
	low.Priority = 1
	create(t, c, low)
	settle(t, c, bound("low", "b"))

	newGang(t, c, "g", 1, 9)
	first, second := member("g1", "g", 4), member("g2", "g", 4)
	first.Priority, second.Priority = 9, 9
	create(t, c, first, second)
	settle(t, c, bound("g1", "a"))
	wantPod(t, c, berth.PodInfo{Name: "low", Phase: berth.Running, Node: "b"})
}

// twoMembers returns a cluster in which a gang of priority 1 with the given
// minimum fills the nodes a and b.
func twoMembers(t *testing.T, minMember int) *berth.Cluster {
	t.Helper()
	c := cluster(t, node("a", 4, 9), node("b", 4, 9))
	newGang(t, c, "low", minMember, 1)
	first, second := member("low1", "low", 4), member("low2", "low", 4)
	first.Priority, second.Priority = 1, 1
	create(t, c, first, second)
	settle(t, c, bound("low1", "a"), bound("low2", "b"))
	return c
}

func TestMinimumOfAGangIsEvictedAsAWhole(t *testing.T) {
	c := twoMembers(t, 2)
	create(t, c, ranked("high", 4, 9))
	settle(t, c,
		evicted("low1", "a"), evicted("low2", "b"),
		nominated("high", "a"), bound("high", "a"))
	wantGang(t, c, "low", 0, 0)
}

func TestMemberBeyondTheMinimumIsEvictedAlone(t *testing.T) {
	c := twoMembers(t, 1)
	create(t, c, ranked("high", 4, 9))
	settle(t, c, evicted("low2", "b"), nominated("high", "b"), bound("high", "b"))
	wantGang(t, c, "low", 0, 1)
}

func TestSurplusMemberFallsWithTheCoreOfItsGang(t *testing.T) {
	c := cluster(t, node("a", 4, 9), node("b", 4, 9), node("c", 1, 9))
	newGang(t, c, "low", 2, 1)
	var pods []berth.Pod
	for _, spec := range []struct {
		name, host string
		cpu        int
	}{{"low1", "a", 4}, {"low2", "b", 4}, {"low3", "c", 1}} {
		p := member(spec.name, "low", spec.cpu)
		p.Priority = 1
		p.NodeSelector = map[string]string{"host": spec.host}
		pods = append(pods, p)
	}
	create(t, c, pods...)
	settle(t, c, bound("low1", "a"), bound("low2", "b"), bound("low3", "c"))

	// low3 is in nobody's way, but cannot stay without the others.
	create(t, c, ranked("high", 4, 9))
	settle(t, c,
		evicted("low1", "a"), evicted("low2", "b"), evicted("low3", "c"),
		nominated("high", "a"), bound("high", "a"))
}

// waitingGang returns a cluster of one node in which the members g1 and g2 of
// the gang g are nominated and wait for the pod "low" to be gone. Two CPUs of
// the node are free.
func waitingGang(t *testing.T, minMember int) *berth.Cluster {
	t.Helper()
	c := cluster(t, node("a", 8, 9))
	low := ranked("low", 6, 1)
	low.Grace = 5
	create(t, c, low)
	settle(t, c, bound("low", "a"))

	newGang(t, c, "g", minMember, 9)
	first, second := member("g1", "g", 3), member("g2", "g", 3)
	first.Priority, second.Priority = 9, 9
	create(t, c, first, second)
	settle(t, c, evicted("low", "a"), nominated("g1", "a"), nominated("g2", "a"))
	return c
}

func TestGangNominationReservesForEveryMember(t *testing.T) {
	c := waitingGang(t, 2)
	create(t, c, ranked("small", 2, 0))
	settle(t, c)
	wantPod(t, c, berth.PodInfo{Name: "g2", Phase: berth.Pending, Nominated: "a"})

	must(t, c.Advance(5))
	settle(t, c, bound("g1", "a"), bound("g2", "a"), bound("small", "a"))
}

func TestNominationEndsWhenTheGangIsIncomplete(t *testing.T) {
	c := waitingGang(t, 2)
	create(t, c, ranked("small", 2, 0))
	must(t, c.DeletePod("g2"))
	wantPod(t, c, berth.PodInfo{Name: "g1", Phase: berth.Pending})
	settle(t, c, bound("small", "a"))
}

// urgent returns a member of a gang called g that has priority 9.
func urgent(name string, cpu int) berth.Pod {
	p := member(name, "g", cpu)
	p.Priority = 9
	return p
}

func TestNominationEndsWhenARunningMemberIsLost(t *testing.T) {
	c := cluster(t, node("a", 4, 9))
	newGang(t, c, "g", 2, 9)
	create(t, c, urgent("g1", 1), urgent("g2", 1))
	settle(t, c, bound("g1", "a"), bound("g2", "a"))
	must(t, c.DeletePod("g2"))
	low := ranked("low", 3, 1)
	low.Grace = 5
	create(t, c, low)
	settle(t, c, bound("low", "a"))
	create(t, c, urgent("g3", 3))
	settle(t, c, evicted("low", "a"), nominated("g3", "a"))

	must(t, c.DeletePod("g1"))
	wantPod(t, c, berth.PodInfo{Name: "g3", Phase: berth.Pending})
}

func TestEveryNominatedMemberReservesItsNode(t *testing.T) {
	c := cluster(t, node("a", 4, 9), node("b", 4, 9))
	low1, low2 := ranked("low1", 4, 1), ranked("low2", 4, 1)
	low1.Grace, low2.Grace = 5, 5
	create(t, c, low1, low2)
	settle(t, c, bound("low1", "a"), bound("low2", "b"))
	newGang(t, c, "g", 2, 9)
	create(t, c, urgent("g1", 3), urgent("g2", 3))
	settle(t, c, evicted("low1", "a"), evicted("low2", "b"), nominated("g1", "a"), nominated("g2", "b"))

	create(t, c, ranked("small", 0, 0))
	settle(t, c)
}

func TestNominationEndsForAllWhenANominatedMemberIsDeleted(t *testing.T) {
	c := waitingGang(t, 1)
	create(t, c, ranked("small", 2, 0))
	must(t, c.DeletePod("g2"))
	wantPod(t, c, berth.PodInfo{Name: "g1", Phase: berth.Pending})
	settle(t, c, bound("small", "a"))
}

func TestPlacingSomeMembersEndsTheNomination(t *testing.T) {
	c := waitingGang(t, 1)
	must(t, c.AddNode(node("b", 3, 9)))
	settle(t, c, bound("g1", "b"))
	wantPod(t, c, berth.PodInfo{Name: "g2", Phase: berth.Pending})

	create(t, c, ranked("small", 2, 0))
	settle(t, c, bound("small", "a"))
}

func TestGangKeepsThePlaceOfItsCreation(t *testing.T) {
	c := cluster(t, node("a", 1, 9))
	newGang(t, c, "g", 1, 0)
	create(t, c, pod("single", "x", 1), member("g1", "g", 1))
	settle(t, c, bound("g1", "a"))
}

func TestDeletingAGangDeletesItsMembers(t *testing.T) {
	c := cluster(t, node("a", 1, 9))
	newGang(t, c, "g", 1, 0)
	first := member("g1", "g", 1)
	first.Grace = 3
	create(t, c, first, member("g2", "g", 1))
	settle(t, c, bound("g1", "a"))

	must(t, c.DeleteGang("g"))
	wantPod(t, c, berth.PodInfo{Name: "g1", Phase: berth.Terminating, Node: "a"})
	wantGone(t, c, "g2")
	if got, ok := c.Gang("g"); ok {
		t.Fatalf("Gang(g) = %+v after DeleteGang", got)
	}

	// The name is free again, and the old member is not a member of the new gang.
	newGang(t, c, "g", 1, 7)
	wantGang(t, c, "g", 0, 0)
}

func TestTerminatingPodIsNoLongerAMember(t *testing.T) {
	c := cluster(t, node("a", 9, 9))
	newGang(t, c, "g", 2, 0)
	first := member("g1", "g", 1)
	first.Grace = 3
	create(t, c, first, member("g2", "g", 1))
	settle(t, c, bound("g1", "a"), bound("g2", "a"))

	must(t, c.DeletePod("g1"))
	wantGang(t, c, "g", 0, 1)
	create(t, c, member("g3", "g", 1))
	settle(t, c, bound("g3", "a"))
}

func TestGangErrors(t *testing.T) {
	c := cluster(t)
	newGang(t, c, "g", 1, 3)
	stranger := member("p", "nowhere", 1)
	mismatch := member("p", "g", 1)
	matching := member("p", "g", 1)
	matching.Priority = 3
	create(t, c, matching)

	tests := []struct {
		name string
		got  error
		want error
	}{
		{"empty name", c.CreateGang(berth.Gang{MinMember: 1}), berth.ErrInvalid},
		{"no members needed", c.CreateGang(berth.Gang{Name: "h"}), berth.ErrInvalid},
		{"invalid before exists", c.CreateGang(berth.Gang{Name: "g"}), berth.ErrInvalid},
		{"gang exists", c.CreateGang(berth.Gang{Name: "g", MinMember: 1}), berth.ErrExists},
		{"delete unknown", c.DeleteGang("h"), berth.ErrNotFound},
		{"delete empty", c.DeleteGang(""), berth.ErrInvalid},
		{"priority of another", c.CreatePod(mismatch), berth.ErrInvalid},
		{"exists before not found", c.CreatePod(stranger), berth.ErrExists},
		{"unknown gang", c.CreatePod(member("q", "nowhere", 1)), berth.ErrNotFound},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, tt.got, tt.want)
		}
	}
	wantGang(t, c, "g", 1, 0)
}

// Eight alike members on eight nodes that cannot all start, with plenty of
// pods that might be evicted for them.
func TestHopelessGangIsGivenUpInTime(t *testing.T) {
	c := berth.New()
	for i, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		must(t, c.AddNode(zoned(name, []string{"east", "west"}[i%2], 8)))
	}
	for i := range 20 {
		create(t, c, pod("low"+string(rune('a'+i)), "low", 1))
	}
	if got := len(c.Settle()); got != 20 {
		t.Fatalf("bound %d pods, want 20", got)
	}

	newGang(t, c, "big", 8, 5)
	for i := range 8 {
		p := member("big"+string(rune('1'+i)), "big", 1)
		p.Priority = 5
		s := spread("big", 1)
		s.MinDomains = 3 // there are two zones: one member each at most
		p.Spread = []berth.Spread{s}
		create(t, c, p)
	}
	start := time.Now()
	settle(t, c)
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("Settle took %v", took)
	}
}

func TestLosingARunningMemberEndsTheNomination(t *testing.T) {
	c := cluster(t, node("a", 4, 9))
	newGang(t, c, "g", 2, 9)
	stays, goes := member("stays", "g", 1), member("goes", "g", 1)
	stays.Priority, goes.Priority = 9, 9
	create(t, c, stays, goes)
	settle(t, c, bound("stays", "a"), bound("goes", "a"))
	must(t, c.DeletePod("goes"))

	low := ranked("low", 3, 1)
	low.Grace = 5
	create(t, c, low)
	settle(t, c, bound("low", "a"))
	next := member("next", "g", 3)
	next.Priority = 9
	create(t, c, next)
	settle(t, c, evicted("low", "a"), nominated("next", "a"))

	// next was nominated, stays was not: the gang is what became incomplete.
	must(t, c.DeletePod("stays"))
	wantPod(t, c, berth.PodInfo{Name: "next", Phase: berth.Pending})
}

func TestEveryNominatedMemberHoldsItsNode(t *testing.T) {
	c := cluster(t, node("a", 4, 9), node("b", 4, 9))
	first, second := ranked("low1", 4, 1), ranked("low2", 4, 1)
	first.Grace, second.Grace = 5, 5
	create(t, c, first, second)
	settle(t, c, bound("low1", "a"), bound("low2", "b"))

	newGang(t, c, "g", 2, 9)
	one, two := member("g1", "g", 3), member("g2", "g", 3)
	one.Priority, two.Priority = 9, 9
	create(t, c, one, two)
	settle(t, c,
		evicted("low1", "a"), evicted("low2", "b"),
		nominated("g1", "a"), nominated("g2", "b"))

	// Not even a pod without requests fits beside a reserved member.
	create(t, c, ranked("small", 0, 0))
	settle(t, c)
}
