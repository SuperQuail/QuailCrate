---
type: feat
scope: settings
packages:
  go@quailcrate: minor
---

Settings gains a Cards gallery that lists every desktop widget the enabled plugins declare, previews each one with its real view, and drags new instances onto the desktop. The host initialises their plugin state through a new widget.create event, and any card can be removed again from its context menu.
