package berth

import (
	"maps"
	"slices"
)

// Now returns the current time in ticks.
func (c *Cluster) Now() int {
	return c.now
}

// Pod describes the pod with the given name, if there is one.
func (c *Cluster) Pod(name string) (PodInfo, bool) {
	p, ok := c.pods[name]
	if !ok {
		return PodInfo{}, false
	}
	return p.info(), true
}

// Pods describes all pods that are not gone, in order of creation.
func (c *Cluster) Pods() []PodInfo {
	infos := make([]PodInfo, 0, len(c.order))
	for _, p := range c.order {
		infos = append(infos, p.info())
	}
	return infos
}

// Nodes describes all nodes, in order of name.
func (c *Cluster) Nodes() []NodeInfo {
	infos := make([]NodeInfo, 0, len(c.nodes))
	for _, name := range slices.Sorted(maps.Keys(c.nodes)) {
		n := c.nodes[name]
		infos = append(infos, NodeInfo{
			Name:       name,
			FreeCPU:    c.freeCPU(n),
			FreeMemory: c.freeMemory(n),
		})
	}
	return infos
}

// Gang describes the gang with the given name. As gangs are not supported yet,
// there is never one.
func (c *Cluster) Gang(string) (GangInfo, bool) {
	return GangInfo{}, false
}

func (p *pod) info() PodInfo {
	info := PodInfo{Name: p.spec.Name, Phase: p.phase, Node: p.node}
	if p.nom != nil {
		info.Nominated = p.nom.node
	}
	return info
}
