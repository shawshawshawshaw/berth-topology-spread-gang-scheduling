package tests

import (
	"testing"

	"berth"
)

func TestMostFreeCPUWinsThenName(t *testing.T) {
	c := cluster(t, node("c", 6, 10), node("b", 8, 10), node("a", 6, 10))
	create(t, c, pod("p", "x", 2), pod("q", "x", 1), pod("r", "x", 1))
	settle(t, c, bound("p", "b"), bound("q", "a"), bound("r", "b"))
}

func TestPriorityThenAgeDecidesTheOrder(t *testing.T) {
	c := cluster(t, node("a", 2, 10))
	urgent := pod("urgent", "x", 1)
	urgent.Priority = 5
	create(t, c, pod("old", "x", 1), pod("young", "x", 1), urgent)
	settle(t, c, bound("urgent", "a"), bound("old", "a"))
	wantPod(t, c, berth.PodInfo{Name: "young", Phase: berth.Pending})
}

func TestCordonTaintsAndSelectorRestrictNodes(t *testing.T) {
	cordoned := node("a", 9, 9)
	cordoned.Cordoned = true
	tainted := node("b", 8, 9)
	tainted.Taints = []string{"gpu", "spot"}
	c := cluster(t, cordoned, tainted, node("c", 2, 9))

	half := pod("half", "x", 1)
	half.Tolerations = []string{"gpu"}
	full := pod("full", "x", 1)
	full.Tolerations = []string{"gpu", "spot"}
	picky := pod("picky", "x", 1)
	picky.NodeSelector = map[string]string{"host": "a"}
	create(t, c, half, full, picky)
	settle(t, c, bound("half", "c"), bound("full", "b"))
	wantPod(t, c, berth.PodInfo{Name: "picky", Phase: berth.Pending})

	must(t, c.UpdateNode(node("a", 9, 9)))
	settle(t, c, bound("picky", "a"))
}

func TestMemoryLimitsPlacement(t *testing.T) {
	c := cluster(t, node("a", 10, 1), node("b", 5, 4))
	big := pod("p", "x", 1)
	big.Memory = 3
	create(t, c, big)
	settle(t, c, bound("p", "b"))
}

func TestPendingPodIsPlacedWhenRoomAppears(t *testing.T) {
	c := cluster(t)
	create(t, c, pod("p", "x", 2))
	settle(t, c)

	must(t, c.AddNode(node("a", 1, 4)))
	settle(t, c)
	must(t, c.UpdateNode(node("a", 2, 4)))
	settle(t, c, bound("p", "a"))

	create(t, c, pod("q", "x", 2))
	settle(t, c)
	must(t, c.DeletePod("p"))
	settle(t, c, bound("q", "a"))
}

func TestDeletedPendingPodIsNotScheduled(t *testing.T) {
	c := cluster(t)
	create(t, c, pod("p", "x", 1))
	settle(t, c)
	must(t, c.DeletePod("p"))
	wantGone(t, c, "p")
	must(t, c.AddNode(node("a", 4, 4)))
	settle(t, c)
}
