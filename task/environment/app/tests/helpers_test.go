package tests

import (
	"slices"
	"testing"

	"berth"
)

// node returns a node named name that is labelled with its own name as host.
func node(name string, cpu, memory int) berth.Node {
	return berth.Node{Name: name, CPU: cpu, Memory: memory, Labels: map[string]string{"host": name}}
}

func zoned(name, zone string, cpu int) berth.Node {
	n := node(name, cpu, 100)
	n.Labels["zone"] = zone
	return n
}

// pod returns a pod with the label app=app and the given CPU request.
func pod(name, app string, cpu int) berth.Pod {
	return berth.Pod{Name: name, CPU: cpu, Memory: 1, Labels: map[string]string{"app": app}}
}

func term(app, key string) berth.Term {
	return berth.Term{Selector: map[string]string{"app": app}, TopologyKey: key}
}

func cluster(t *testing.T, nodes ...berth.Node) *berth.Cluster {
	t.Helper()
	c := berth.New()
	for _, n := range nodes {
		must(t, c.AddNode(n))
	}
	return c
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func create(t *testing.T, c *berth.Cluster, pods ...berth.Pod) {
	t.Helper()
	for _, p := range pods {
		must(t, c.CreatePod(p))
	}
}

func bound(pod, node string) berth.Event {
	return berth.Event{Kind: berth.Bound, Pod: pod, Node: node}
}

func evicted(pod, node string) berth.Event {
	return berth.Event{Kind: berth.Evicted, Pod: pod, Node: node}
}

func nominated(pod, node string) berth.Event {
	return berth.Event{Kind: berth.Nominated, Pod: pod, Node: node}
}

// settle runs Settle and checks what it did.
func settle(t *testing.T, c *berth.Cluster, want ...berth.Event) {
	t.Helper()
	if got := c.Settle(); !slices.Equal(got, want) {
		t.Fatalf("Settle:\n got %v\nwant %v", got, want)
	}
}

func wantPod(t *testing.T, c *berth.Cluster, want berth.PodInfo) {
	t.Helper()
	got, ok := c.Pod(want.Name)
	if !ok || got != want {
		t.Fatalf("Pod(%q) = %+v, %v; want %+v", want.Name, got, ok, want)
	}
}

func wantGone(t *testing.T, c *berth.Cluster, name string) {
	t.Helper()
	if got, ok := c.Pod(name); ok {
		t.Fatalf("Pod(%q) = %+v; want it gone", name, got)
	}
}
