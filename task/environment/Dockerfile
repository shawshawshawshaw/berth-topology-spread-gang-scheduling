# golang:1.25-bookworm (Go 1.25.14), pinned by digest (multi-arch index); it also ships the python3 that runs the grader
FROM golang:1.25-bookworm@sha256:3b4a11519ad929d1e1d261a12cff056f0c85b735253d7d861346b9c6f8b36437
ENV GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-buildvcs=false CGO_ENABLED=0 PYTHONDONTWRITEBYTECODE=1
RUN python3 -c "import json, hashlib, tempfile, subprocess, concurrent.futures"
WORKDIR /app
COPY app/ /app/

# Fail the build early if the shipped project is not healthy; this also fills the build cache.
RUN go build ./... && go vet ./... && go test ./... && test -z "$(gofmt -l .)"
