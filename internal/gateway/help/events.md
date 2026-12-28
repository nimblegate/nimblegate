# Events

The gateway's event log: every change made through the dashboard or the CLI that is not a push - repo registrations, archives and restores, policy and linter changes, whitelist edits, scan recommendations, SSH key and credential changes, and new builds. Pushes themselves are in the [Feed](/feed).

## Key actions

- **Repo**: the drop-down narrows to one repo; **show** picks how many recent events to load (50 to all).
- **Filter events**: the search box matches anything in a row as you type.
- **Category chips** show or hide each kind: **lifecycle** (add, archive, restore, layout migration), **scan** (first-push scan, recommendation applied, dismissed or rescanned), **tuning** (frame severity, gating on or off, linter changes), **whitelist** (entries added or removed) and **other** (SSH keys, credentials, key groups, time estimates, build updates).
- Each row shows the time, the event name, the repo, and the details in words (for example which frame changed to which severity).

## Events vs. Feed

- **Feed** = pushes only, decision-focused.
- **Events** = what someone changed. Use it for "what happened at 14:37?" or "did someone change the kit?"

## Common gotchas

- Events are on-disk and can't be edited or deleted from the UI. The maintenance loop drops events older than `[maintenance.events] retention` (default `720h`, 30 days) in `<policy-root>/gateway.toml`.
- Credential-update events record only the fact and the time, never the token.
- **Process restarts** (crashes, manual restart, container recreates) don't appear here. For the container install they go to `docker logs nimblegate`; for bare-metal they go to the systemd journal (`journalctl -u nimblegate-dashboard.service`, the unit name kept the v0.1.0 codename). The dashboard does emit a **`build-update`** event when the running binary's SHA differs from the prior start (formatted `build abc1234 → build d9fe903`, with `(dirty)` appended when the binary was built from a working tree with uncommitted changes), so a real version change always shows up here. A restart that loads the *same* binary is silent in events; the process log is the right place to see it.

For depth: [Operations: operator visibility](https://nimblegate.com/docs/operations#operator-visibility).
