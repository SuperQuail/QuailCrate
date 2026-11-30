---
type: perf
scope: build
packages:
  go@quailcrate: patch
---

Optimize Windows CI/release seed packaging (on-demand `-WithSeeds`, `build/seed-cache` caching, single test pass on release, and `scripts/update-seeds.ps1`), delay cold-start background plugin update checks by 45 seconds, improve GitHub rate-limit notices, and add a `-seeds` development flag.
