package tests

import (
	"fmt"
	"testing"
	"time"

	"berth"
)

// The largest sizes of section 7: 40 nodes, 40 alike members, 80 other pods.

// forty returns 40 nodes, n00 to n39, in zones of the given size.
func forty(t *testing.T, cpu, zoneSize int) *berth.Cluster {
	t.Helper()
	c := berth.New()
	for i := range 40 {
		must(t, c.AddNode(zoned(fmt.Sprintf("n%02d", i), fmt.Sprint("z", i/zoneSize), cpu)))
	}
	return c
}

// large creates a gang of 40 alike members, g00 to g39, spread over zones and
// over hosts.
func large(t *testing.T, c *berth.Cluster, minMember, cpu int, constraints ...berth.Spread) {
	t.Helper()
	newGang(t, c, "g", minMember, 9)
	for i := range 40 {
		p := member(fmt.Sprintf("g%02d", i), "g", cpu)
		p.Priority, p.Spread = 9, constraints
		create(t, c, p)
	}
}

func overHosts(skew int) berth.Spread {
	s := spread("g", skew)
	s.TopologyKey = "host"
	return s
}

// fill creates 80 pods of one CPU and priority 1, two for each node, and
// returns where they are bound.
func fill(t *testing.T, c *berth.Cluster) []berth.Event {
	t.Helper()
	for i := range 80 {
		create(t, c, ranked(fmt.Sprintf("low%02d", i), 1, 1))
	}
	events := c.Settle()
	if len(events) != 80 {
		t.Fatalf("bound %d pods, want 80", len(events))
	}
	return events
}

// quickly runs Settle and checks what it did and that it took no longer than
// the contract allows.
func quickly(t *testing.T, c *berth.Cluster, want ...berth.Event) {
	t.Helper()
	start := time.Now()
	settle(t, c, want...)
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("Settle took %v", took)
	}
}

func TestLargeGangTakesAsManyAsTheSkewAllows(t *testing.T) {
	// 30 nodes in one zone and 10 in the other, one member on each at most.
	c := forty(t, 1, 30)
	large(t, c, 1, 1, spread("g", 1), overHosts(1))
	var want []berth.Event
	for i := range 11 {
		want = append(want, bound(fmt.Sprintf("g%02d", i), fmt.Sprintf("n%02d", i)))
	}
	for i := range 10 {
		want = append(want, bound(fmt.Sprintf("g%02d", 11+i), fmt.Sprintf("n%02d", 30+i)))
	}
	quickly(t, c, want...)
}

func TestLargeGangEvictsWhatItNeeds(t *testing.T) {
	c := forty(t, 2, 10)
	low := fill(t, c)
	large(t, c, 40, 2, spread("g", 1), overHosts(1))

	node := make(map[string]string)
	for _, e := range low {
		node[e.Pod] = e.Node
	}
	var want []berth.Event
	for i := range 80 {
		name := fmt.Sprintf("low%02d", i)
		want = append(want, evicted(name, node[name]))
	}
	for _, event := range []func(string, string) berth.Event{nominated, bound} {
		for i := range 40 {
			want = append(want, event(fmt.Sprintf("g%02d", i), fmt.Sprintf("n%02d", i)))
		}
	}
	quickly(t, c, want...)
}

func TestHopelessLargeGangEvictsNothing(t *testing.T) {
	// There are four zones, so with five wanted each takes one member at most.
	c := forty(t, 2, 10)
	fill(t, c)
	wide := spread("g", 1)
	wide.MinDomains = 5
	large(t, c, 5, 1, wide, overHosts(2))
	quickly(t, c)
	wantGang(t, c, "g", 40, 0)
}

func TestLargeGangOneNodeShortWaits(t *testing.T) {
	// One member per node, and one node is closed to the gang.
	c := forty(t, 2, 10)
	cordoned := zoned("n39", "z3", 2)
	cordoned.Cordoned = true
	must(t, c.UpdateNode(cordoned))
	for i := range 39 {
		create(t, c, ranked(fmt.Sprintf("low%02d", i), 1, 1))
	}
	c.Settle()
	large(t, c, 40, 1, spread("g", 40), overHosts(1))
	quickly(t, c)

	must(t, c.UpdateNode(zoned("n39", "z3", 2)))
	if got := c.Settle(); len(got) != 40 {
		t.Fatalf("Settle did %d things, want the 40 members bound", len(got))
	}
	wantGang(t, c, "g", 0, 40)
}
