package tests

import (
	"testing"

	"berth"
)

// evenly returns a pod labelled app=web that is spread over zones with its like.
func evenly(name string) berth.Pod {
	p := pod(name, "web", 1)
	p.Spread = []berth.Spread{{Selector: map[string]string{"app": "web"}, TopologyKey: "zone", MaxSkew: 1}}
	return p
}

func TestPodsTakeTurnsBetweenZones(t *testing.T) {
	c := cluster(t, zoned("a", "east", 10), zoned("b", "west", 4))
	create(t, c, evenly("p1"), evenly("p2"), evenly("p3"))
	settle(t, c, bound("p1", "a"), bound("p2", "b"), bound("p3", "a"))
}

func TestCordonedZoneHoldsBackTheSecondPod(t *testing.T) {
	cordoned := zoned("b", "west", 9)
	cordoned.Cordoned = true
	c := cluster(t, zoned("a", "east", 9), cordoned)
	create(t, c, evenly("p1"), evenly("p2"))
	settle(t, c, bound("p1", "a"))

	must(t, c.UpdateNode(zoned("b", "west", 9)))
	settle(t, c, bound("p2", "b"))
}

func TestRemovingTheEmptyZoneLetsThePodIn(t *testing.T) {
	cordoned := zoned("b", "west", 9)
	cordoned.Cordoned = true
	c := cluster(t, zoned("a", "east", 9), cordoned)
	create(t, c, evenly("p1"), evenly("p2"))
	settle(t, c, bound("p1", "a"))

	must(t, c.RemoveNode("b"))
	settle(t, c, bound("p2", "a"))
}
