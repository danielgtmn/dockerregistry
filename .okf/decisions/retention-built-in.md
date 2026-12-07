---
type: Decision
title: Retention built in
description: docker-cleanup's tag selection is ported to Go and runs inside the registry, followed by garbage collection.
tags: [decision, retention]
generated: { by: claude-code/claude-opus-5-5, at: 2026-12-07T12:00:00Z }
sources:
  - id: policy
    resource: https://github.com/ownlabs-dev/dockerregistry/blob/main/internal/retention/policy.go
    title: internal/retention/policy.go
---

# Decision

`SortEligibleByNewestFirst` and `SelectTagsToPrune` are ported one to one (with their tests), as are
the glob patterns (picomatch with `dot: true`) and the cron schedule. Rules are stored per repository
pattern; the -retention-* settings act as one rule for the rest, like docker-cleanup's variables.

# Differences from docker-cleanup

* Only the tag is deleted, not the manifest: docker-cleanup deleted by digest and so removed every tag of
  the same image, protected ones included. A manifest left without tags is removed by garbage collection.
* Build times are read once when a manifest is pushed, not fetched per tag on each run.
* Garbage collection of blobs is part of the run; docker-cleanup left it to the registry.
