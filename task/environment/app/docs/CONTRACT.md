# The berth contract

berth decides which pod runs on which node. This document is the reference for its behaviour. Everything is deterministic: the same calls give the same
results.

**Status.** Topology spread (section 5) and gangs (section 6) are not implemented yet: today `CreatePod` returns `ErrUnsupported` for a pod with `Spread` or
`Gang`, and so do `CreateGang` and `DeleteGang`. The other sections already describe how these features act together with the rest. For clusters without
spread constraints and gangs, everything in this document holds today and has to keep holding.

## 1. Calls

| Call | Effect |
|---|---|
| `New()` | an empty cluster at time 0 |
| `AddNode(n)` | adds a node |
| `UpdateNode(n)` | replaces everything about the node called `n.Name`; the pods on it stay, whatever the new values are |
| `RemoveNode(name)` | removes the node; the pods on it are gone at once |
| `CreatePod(p)` | adds a pending pod |
| `DeletePod(name)` | a pending pod is gone at once; a running pod is *ended* (section 2); for a terminating pod nothing changes |
| `CreateGang(g)` | adds a gang without members |
| `DeleteGang(name)` | removes the gang and does to each of its members what `DeletePod` does; the name is free at once |
| `Advance(ticks)` | lets time pass |
| `Settle()` | schedules (section 4) and returns what it did, in order |
| `Now()`, `Pod(name)`, `Pods()`, `Nodes()`, `Gang(name)` | report the current state and change nothing. `Pods` is in order of creation, `Nodes` in order of name |

Names are ordered as Go compares strings. Older and younger always refer to the creation of a pod or gang, not to when a pod was placed.

Pods are placed, evicted and nominated by `Settle` only. The other calls never do any of this.

**Errors.** A call that returns an error changes nothing. If several errors apply, `ErrInvalid` comes before `ErrExists`, and `ErrExists` before `ErrNotFound`.
- `ErrInvalid`: an empty name, in any call; a negative `CPU`, `Memory`, `Grace` or number of ticks; an empty `TopologyKey`; `MaxSkew` below 1; `MinDomains` below 0; `MinMember` below 1;
  a pod whose `Priority` differs from that of its gang.
- `ErrExists`: the name is in use by another object of the same kind. The name of a pod is in use until the pod is gone.
- `ErrNotFound`: there is no node, pod or gang with this name; for `CreatePod`, there is no gang called `p.Gang`.

**Copies.** The cluster keeps its own copy of what it is given. A caller that later changes a map or slice it has passed in does not change the cluster. Likewise,
what a call returns belongs to the caller.

**Selectors.** A selector matches a set of labels that contains all its pairs. An empty selector matches everything.

**Domains.** For a topology key, the nodes that have a label with this key and the same value form one domain. A node without the label is in no domain.

## 2. Pods

A pod is *pending*, then *running* on a node, then *terminating* on that node, then gone. A running pod is *ended* by `DeletePod`, `DeleteGang` or eviction: it is terminating
from then on and is gone when `Grace` ticks have passed; with `Grace` 0 it is gone at once. A gone pod never comes back.

What a pod counts for, as seen by another pod that is to be placed:

| The pod is | its CPU and memory | its labels, for affinity | its labels, for anti-affinity | its own anti-affinity rules | its labels, for spread |
|---|---|---|---|---|---|
| pending | no | no | no | no | no |
| running | yes | yes | yes | yes | yes |
| terminating | yes | **no** | yes | yes | **no** |

## 3. Valid placements

A *placement* assigns nodes to one or more pending pods of one unit (section 4). To judge it, look at the cluster **as it would be with all pods of the placement running
on their nodes**. The placement is valid if in that state the following holds for every pod `p` of the placement, on its node `n`:

1. **Node.** `n` is not cordoned, every taint of `n` is among the tolerations of `p`, and the node selector of `p` matches the labels of `n`.
2. **Resources.** The pods on `n` together request no more than the CPU of `n` and no more than the memory of `n`.
3. **Affinity.** For each affinity term of `p`, `n` is in a domain of the topology key, and a pod other than `p` that the selector matches is in the same domain. If the
   selector matches no pod in the whole cluster other than `p`, it is enough that `n` is in a domain and the selector matches `p` itself. (Only pods whose labels count for affinity are meant, see section 2.)
4. **Anti-affinity.** For each anti-affinity term of `p`, no other pod that the selector matches is in the domain of `n`. Equally, for each other pod in the cluster and each of *its*
   anti-affinity terms whose selector matches `p`, `n` is not in the domain of that pod's node. Where a node is in no domain of the topology key, the term is met.
5. **Spread.** Every spread constraint of `p` holds (section 5).

Rules 3 to 5 are only about the pods of the placement: pods that are running already stay where they are, even if their own affinity or spread no longer holds.

## 4. Scheduling

**Units and their order.** A *unit* is a pending pod without a gang, or a gang with at least one pending member. A gang is *complete* while its pending and running members
together are at least `MinMember`; an incomplete gang is not considered. Units are considered in queue order: higher priority first, among equals the one that was created first
(for a gang, the creation of the gang counts, not that of its members).

**Which placement.** Nodes are ranked by free CPU (CPU of the node minus the requests of the pods on it), most first, among equals by name. For a single pod, the valid placement on the
best-ranked node is chosen. For a gang see section 6. The ranking is made once, before anything is placed, for the cluster the placement is looked for in.

**Settle.** `Settle` considers the units in queue order. To consider unit `U`:
1. If there is a valid placement, the chosen one is carried out: its pods run from now on (`Bound`, in order of creation).
2. Otherwise, if `U` holds a nomination and not all victims of that nomination are gone, nothing happens.
3. Otherwise the nomination of `U`, if it holds one, ends. Then, if `U` can make room by eviction, it does.

As soon as anything has changed, including the end of a nomination, `Settle` starts again from the first unit. It returns when considering any unit would change nothing. So a unit
that could be placed never stays pending after `Settle`, whatever the reason was why it had to wait before.

**Eviction.** `U` may evict running pods whose priority is lower than its own. They are divided into *blocks*: a pod without a gang is a block; for gangs see section 6. The victims are
found as follows.
1. Suppose all blocks were gone. If there is no valid placement of `U` then, `U` evicts nothing.
2. Go through the blocks, highest priority first, among equals the one with the oldest pod first. Each block is put back if there is still a valid placement of `U` with it, with the blocks
   put back before it, and without those that have not been looked at yet. Otherwise it stays out.
3. The blocks that stayed out are the victims. They are ended (`Evicted`, in order of creation of the pods), and `U` is given a nomination: the placement chosen when the victims are
   gone (`Nominated`, in order of creation of the pods).

Pods that were terminating already are not candidates; they count as in section 2 throughout.

**Nominations.** A nomination says on which nodes a unit expects to run. It reserves the room against the units behind it: when a unit is considered, take the units *ahead of it* in queue
order that hold a nomination. A placement of the unit is valid only if it is valid in the cluster as it is **and** also valid in the cluster where, in addition, all pods nominated by those
units are running on the nodes they are nominated to. This applies wherever section 4 or 6 speaks of a valid placement. Ranks are not affected by nominations, and a unit is not affected by its own
nomination or by those of units behind it.

A nomination ends when
- its unit is placed, even if only some of the nominated pods are,
- its unit is considered, all victims are gone, and there is no valid placement (above),
- one of the nominated pods or one of the nodes they are nominated to is removed, or
- its unit is a gang that is no longer complete.

It ends for all pods of the unit together, and at once, that is, during the call that causes it, not only at the next `Settle`. Changes to a node (`UpdateNode`) do not end a nomination.

## 5. Topology spread

A spread constraint of `p` limits how unevenly the pods that match `Selector` are distributed over the domains of `TopologyKey`.

- The *eligible nodes* are those that have a label with the key `TopologyKey` and match the node selector of `p`. Taints and cordons make no difference here: such nodes are eligible as well.
- The *domains* of the constraint are those that contain an eligible node.
- The *count* of a domain is the number of pods on its **eligible** nodes that `Selector` matches and that count for spread (section 2).
- The *minimum* is the lowest count of all domains, where a domain without matching pods counts 0. If there are fewer domains than `MinDomains`, the minimum is 0.

The constraint holds if `n` is eligible and the count of the domain of `n` exceeds the minimum by at most `MaxSkew`. As everywhere in section 3, this is judged with all pods of the placement
running, `p` included; `p` is counted only if `Selector` matches it.

## 6. Gangs

The members of a gang are the pods created with its name. They can be created, and created again, at any time while the gang exists. A terminating pod is no longer a member.

**All or nothing.** The *need* of a gang is `MinMember` minus the number of its running members, but at least 1. A placement of a gang places at least as many pending members as the need;
a placement with fewer is not valid. It need not place all pending members; the others stay pending.

**Which placement.** Among the valid placements, those with the most members are preferred. Among these, compare what happens to the pending members, in order of creation: the first member for which two
placements differ decides, a better-ranked node before a worse one, and any node before staying pending.

**Eviction.** A gang evicts only while fewer than `MinMember` members are running. The placement it is given a nomination for is chosen in the same way as any other.

**As victims.** The running members of a gang are divided into blocks like this: the `MinMember` oldest of them (all, if there are no more than that) are one block, the *core*; every other running
member is a block of its own. Such a member can only be put back if the core of its gang has been put back.

## 7. Sizes

Two pending members of a gang are *alike* if they differ in nothing but their names. `Settle` returns within ten seconds

- in clusters of up to 6 nodes and 20 other pods, with gangs of up to 5 pending members of any kind,
- in clusters of up to 8 nodes and 20 other pods, with gangs of up to 8 pending members that are alike, and
- in clusters of up to 40 nodes and 80 other pods, with gangs of up to 40 pending members that are alike, provided that each of them has no
  affinity terms, no anti-affinity term whose selector matches the members themselves, and at most two spread constraints; if there are two, each domain (section 1)
  of the one topology key lies within a domain of the other key (hosts within zones, for example).

This holds for every such cluster, whether there is a valid placement or not, and with all that `Settle` has to do in it: evictions and nominations included.
