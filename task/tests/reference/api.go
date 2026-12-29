// Package berth is a small, deterministic container orchestration scheduler.
//
// The behaviour is described in docs/CONTRACT.md. This file holds the types of
// the public interface; the methods are those of Cluster.
package berth

import "errors"

// Errors returned by the methods of Cluster. They are returned as they are,
// never wrapped.
var (
	ErrInvalid     = errors.New("berth: invalid argument")
	ErrExists      = errors.New("berth: name already in use")
	ErrNotFound    = errors.New("berth: not found")
	ErrUnsupported = errors.New("berth: not supported")
)

// Node is a machine pods can run on.
type Node struct {
	Name     string
	Labels   map[string]string
	CPU      int
	Memory   int
	Taints   []string
	Cordoned bool
}

// Term is one inter-pod affinity or anti-affinity rule.
type Term struct {
	Selector    map[string]string
	TopologyKey string
}

// Spread is one topology spread constraint.
type Spread struct {
	Selector    map[string]string
	TopologyKey string
	MaxSkew     int
	MinDomains  int
}

// Pod is a request to run something on some node.
type Pod struct {
	Name         string
	Gang         string // name of the gang the pod belongs to, or ""
	Labels       map[string]string
	CPU          int
	Memory       int
	Priority     int
	Grace        int // ticks between the end of the pod and its disappearance
	NodeSelector map[string]string
	Tolerations  []string
	Affinity     []Term
	AntiAffinity []Term
	Spread       []Spread
}

// Gang is a group of pods that is started together or not at all.
type Gang struct {
	Name      string
	MinMember int
	Priority  int
}

// Phase is the state of a pod.
type Phase string

// The phases of a pod.
const (
	Pending     Phase = "Pending"
	Running     Phase = "Running"
	Terminating Phase = "Terminating"
)

// PodInfo describes a pod. Node is "" while the pod is pending; Nominated is
// "" unless the pod holds a nomination.
type PodInfo struct {
	Name      string
	Phase     Phase
	Node      string
	Nominated string
}

// NodeInfo describes a node.
type NodeInfo struct {
	Name       string
	FreeCPU    int
	FreeMemory int
}

// GangInfo describes a gang. Terminating members are not counted.
type GangInfo struct {
	Name    string
	Pending int
	Running int
}

// EventKind says what happened to a pod.
type EventKind string

// The kinds of events.
const (
	Bound     EventKind = "Bound"
	Evicted   EventKind = "Evicted"
	Nominated EventKind = "Nominated"
)

// Event is one thing Settle did. Node is the node the pod was bound to, was
// evicted from, or is nominated to.
type Event struct {
	Kind EventKind
	Pod  string
	Node string
}
