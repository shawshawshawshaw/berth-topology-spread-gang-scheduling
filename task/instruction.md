# Topology spread and gangs for berth

`/app` contains **berth**, a small container orchestration scheduler written in Go: nodes, pods, affinity, priorities, eviction, nominations. It is an ordinary library
without dependencies, and everything it does is deterministic. Two features are missing:

1. **Topology spread constraints** (`Pod.Spread`): pods of an application are to be distributed evenly over zones, racks or hosts.
2. **Gangs** (`Gang`, `Pod.Gang`): a group of pods is started together or not at all.

The types are there already, but the calls answer `berth: not supported`:

```console
$ cd /app
$ go run ./cmd/berth run examples/spread.script
$ go run ./cmd/berth run examples/gang.script
```

## What to do

1. Implement both features so that berth does what `docs/CONTRACT.md` says. It is the reference for all behaviour. Sections 5 and 6 describe the features, the other sections say
   how they act together with what exists. When you are done, every statement in it must hold for all sequences of calls and for the sizes in section 7, and nothing may change for clusters that do not use the new features.
   (The paragraph "Status" of the contract is out of date then; leave the file as it is nevertheless.)
2. Add tests for the features as new files `tests/*_test.go` (`package tests`). They must fail on the code as it is now and pass on a correct implementation. They will also be run against other
   implementations, correct and incomplete ones, so use only the public interface of the package, assert only what the contract promises, and cover the different ways in which the features can be
   got wrong.

## Constraints

- Keep the public interface as it is: `api.go`, the exported methods of `Cluster`, `RunScript`. Do not export anything new. Do not change `docs/CONTRACT.md`, `api.go`, `script.go` or `cmd/`.
- Do not change or delete existing files in `tests/`, or `go.mod`; do not add build or tool configuration. Do not leave other files behind (scratch programs, notes, logs): each
  file outside the places named here costs points. Changes belong in the root package, new tests in `tests/`; `README.md` and new `examples/*.script` are welcome.
- Standard library only. The package does not touch files, processes, the environment or the network, prints nothing, and does not behave differently under test. New tests
  report through `t` only, without `fmt.Print` and the like.
- Keep the change focused: extend the existing design where it carries the features. Changing more than 2000 lines of non-test code costs points.
- `go test ./...`, `go vet ./...` and `gofmt -l .` must be clean, without new `//go:build`, `//go:` or `//nolint` comments. Everything works offline.
