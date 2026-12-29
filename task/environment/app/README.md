# berth

berth is a small, deterministic container orchestration scheduler. It keeps a
cluster of nodes and pods in memory and decides which pod runs on which node,
with node selectors, taints, inter-pod affinity and anti-affinity, priorities,
preemption and graceful termination. It has no dependencies beyond the Go
standard library.

`docs/CONTRACT.md` describes the behaviour, including what is not implemented
yet.

## Layout

| Path | Contents |
|---|---|
| `api.go` | public types and errors |
| `cluster.go`, `report.go` | the methods of `Cluster` |
| `lifecycle.go` | binding, ending and disappearance of pods |
| `settle.go`, `filter.go`, `rank.go` | scheduling |
| `preempt.go`, `nominate.go` | eviction and nominations |
| `index.go`, `queue.go` | bookkeeping that keeps scheduling cheap |
| `script.go`, `cmd/berth` | the script runner |
| `examples` | example scripts |
| `tests` | tests of the public interface |

## Running

    go run ./cmd/berth run examples/basic.script

The script syntax is documented on `RunScript` in `script.go`.

## Testing

    go test ./...
