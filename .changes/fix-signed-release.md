---
type: fix
scope: build
release: false
packages:
  go@quailcrate: patch
---

Restore `-setup`, `-zip`, and `-out` flags when invoking `quailcrate-update-release release` in `scripts/build.ps1`.
