---
name: lanehaul-add-setting
description: Add or change an option in Lanehaul, from storage to the settings window. Use when a feature needs a new user setting.
---

# Add a setting

First ask whether a good default makes the setting unnecessary. If it is needed, edit in `go/`:

1. `internal/engine/manager.go`: add the field with its `json` name to `Settings`, its value to `defaults()`, and limits
   to `clean()`. Older settings files lack the field and get the default, so `false` and `0` must be told apart from
   "not set" only through `defaults()`.
2. Use it. Network settings go through `applyLocked`, which makes a new `Net`; read others with `m.Settings()`.
3. `cmd/lanehaul/frontend/app.js`, `settingsDialog`: add the control to the right page. A yes/no option needs only
   `box("name", "Label")`. Anything else must also be added to `next` in the Save handler.
4. If it is secret, remove it in `App.State`, as is done for login passwords.
5. Add an engine test for what it does and a step in `e2e/ui.py`, then use the `lanehaul-test` skill.
6. Mention it in README.md if people need to know about it.
