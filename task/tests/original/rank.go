package berth

import (
	"cmp"
	"maps"
	"slices"
	"strings"
)

// ranked returns the nodes in the order in which a pod prefers them: the one
// with the most free CPU first, among equals by name.
func (c *Cluster) ranked() []*Node {
	nodes := slices.Collect(maps.Values(c.nodes))
	slices.SortFunc(nodes, func(a, b *Node) int {
		return cmp.Or(
			cmp.Compare(c.freeCPU(b), c.freeCPU(a)),
			strings.Compare(a.Name, b.Name),
		)
	})
	return nodes
}

// freeCPU is negative on a node whose capacity was reduced below its use.
func (c *Cluster) freeCPU(n *Node) int {
	return n.CPU - c.index.used[n.Name].cpu
}

func (c *Cluster) freeMemory(n *Node) int {
	return n.Memory - c.index.used[n.Name].memory
}
