package tests

import (
	"slices"
	"testing"

	"berth"
)

func TestNodesAreReportedInOrderOfName(t *testing.T) {
	c := cluster(t, node("b", 2, 3), node("a", 4, 5))
	want := []berth.NodeInfo{{Name: "a", FreeCPU: 4, FreeMemory: 5}, {Name: "b", FreeCPU: 2, FreeMemory: 3}}
	if got := c.Nodes(); !slices.Equal(got, want) {
		t.Fatalf("Nodes() = %+v, want %+v", got, want)
	}
}

func TestNodeErrors(t *testing.T) {
	c := cluster(t, node("a", 1, 1))
	tests := []struct {
		name string
		got  error
		want error
	}{
		{"empty name", c.AddNode(node("", 1, 1)), berth.ErrInvalid},
		{"negative cpu", c.AddNode(node("b", -1, 1)), berth.ErrInvalid},
		{"invalid before exists", c.AddNode(node("a", 1, -1)), berth.ErrInvalid},
		{"exists", c.AddNode(node("a", 1, 1)), berth.ErrExists},
		{"update unknown", c.UpdateNode(node("b", 1, 1)), berth.ErrNotFound},
		{"update invalid", c.UpdateNode(node("b", -1, 1)), berth.ErrInvalid},
		{"remove unknown", c.RemoveNode("b"), berth.ErrNotFound},
		{"remove empty", c.RemoveNode(""), berth.ErrInvalid},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, tt.got, tt.want)
		}
	}
	if len(c.Nodes()) != 1 {
		t.Errorf("failed calls changed the nodes: %+v", c.Nodes())
	}
}

func TestPodErrors(t *testing.T) {
	c := cluster(t)
	create(t, c, pod("p", "x", 1))

	negativeGrace := pod("q", "x", 1)
	negativeGrace.Grace = -1
	noKey := pod("p", "x", 1)
	noKey.AntiAffinity = []berth.Term{{}}
	noSkew := pod("q", "x", 1)
	noSkew.Spread = []berth.Spread{{TopologyKey: "zone"}}

	tests := []struct {
		name string
		got  error
		want error
	}{
		{"empty name", c.CreatePod(pod("", "x", 1)), berth.ErrInvalid},
		{"negative grace", c.CreatePod(negativeGrace), berth.ErrInvalid},
		{"invalid before exists", c.CreatePod(noKey), berth.ErrInvalid},
		{"spread without skew", c.CreatePod(noSkew), berth.ErrInvalid},
		{"exists", c.CreatePod(pod("p", "x", 1)), berth.ErrExists},
		{"delete unknown", c.DeletePod("q"), berth.ErrNotFound},
		{"delete empty", c.DeletePod(""), berth.ErrInvalid},
		{"negative ticks", c.Advance(-1), berth.ErrInvalid},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, tt.got, tt.want)
		}
	}
	if len(c.Pods()) != 1 || c.Now() != 0 {
		t.Errorf("failed calls changed the cluster: %+v at %d", c.Pods(), c.Now())
	}
}

func TestClusterKeepsItsOwnCopies(t *testing.T) {
	n := node("a", 4, 4)
	n.Taints = []string{"special"}
	c := cluster(t, n)
	p := pod("p", "x", 1)
	p.Tolerations = []string{"special"}
	p.NodeSelector = map[string]string{"host": "a"}
	create(t, c, p)

	n.Taints[0] = "other"
	p.Tolerations[0] = "none"
	p.NodeSelector["host"] = "b"
	settle(t, c, bound("p", "a"))
}

func TestPodsAreReportedInOrderOfCreation(t *testing.T) {
	c := cluster(t)
	create(t, c, pod("z", "x", 1), pod("a", "x", 1))
	must(t, c.DeletePod("z"))
	create(t, c, pod("z", "x", 1))
	want := []berth.PodInfo{{Name: "a", Phase: berth.Pending}, {Name: "z", Phase: berth.Pending}}
	if got := c.Pods(); !slices.Equal(got, want) {
		t.Fatalf("Pods() = %+v, want %+v", got, want)
	}
}

func TestDeletedPodStaysForItsGracePeriod(t *testing.T) {
	c := cluster(t, node("a", 4, 4))
	p := pod("p", "x", 3)
	p.Grace = 5
	create(t, c, p)
	settle(t, c, bound("p", "a"))

	must(t, c.DeletePod("p"))
	wantPod(t, c, berth.PodInfo{Name: "p", Phase: berth.Terminating, Node: "a"})
	must(t, c.Advance(4))
	// Deleting again does not restart the grace period.
	must(t, c.DeletePod("p"))
	if got := c.Nodes()[0].FreeCPU; got != 1 {
		t.Fatalf("FreeCPU = %d while terminating, want 1", got)
	}
	if err := c.CreatePod(pod("p", "x", 1)); err != berth.ErrExists {
		t.Fatalf("name of a terminating pod: got %v, want ErrExists", err)
	}
	must(t, c.Advance(1))
	wantGone(t, c, "p")
	if c.Now() != 5 || c.Nodes()[0].FreeCPU != 4 {
		t.Fatalf("at %d: %+v", c.Now(), c.Nodes())
	}
}

func TestRemovingANodeTakesItsPods(t *testing.T) {
	c := cluster(t, node("a", 4, 4))
	p := pod("p", "x", 1)
	p.Grace = 10
	create(t, c, p, pod("q", "x", 1))
	settle(t, c, bound("p", "a"), bound("q", "a"))
	must(t, c.DeletePod("p"))

	must(t, c.RemoveNode("a"))
	wantGone(t, c, "p")
	wantGone(t, c, "q")
	create(t, c, pod("q", "x", 1))
	settle(t, c)
}

func TestShrunkNodeKeepsItsPodsAndTakesNoMore(t *testing.T) {
	c := cluster(t, node("a", 4, 4))
	create(t, c, pod("p", "x", 3))
	settle(t, c, bound("p", "a"))

	must(t, c.UpdateNode(node("a", 1, 4)))
	wantPod(t, c, berth.PodInfo{Name: "p", Phase: berth.Running, Node: "a"})
	if got := c.Nodes()[0].FreeCPU; got != -2 {
		t.Fatalf("FreeCPU = %d, want -2", got)
	}
	// Not even a pod that requests no CPU fits on an overcommitted node.
	create(t, c, pod("q", "x", 0))
	settle(t, c)
}
