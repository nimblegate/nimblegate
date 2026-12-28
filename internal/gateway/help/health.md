# Health

The gateway's own health: checks that need attention, the services, disk and memory, and notification delivery. **Diagnostics** is the read-only preflight that `nimblegate gateway doctor` prints: gateway-wide checks, each repo's setup, and how to connect a dev machine.

## Layout

Everything is computed when the page loads; **Recheck** reloads it. Two tabs: **Status** (below) and **Diagnostics**.

The top line says "All good" or what needs attention. Four tiles follow: **Relay** (repos relaying upstream), **Disk free** on the policy root, **Queue** (notifications waiting) and **Deadletter** (notifications that gave up). The rail's Health badge counts the same problems: failing relays, low disk, and a failed scan-folder cleanup.

## Checks

Problems first.

- **Whitelist**: "all load", or a repo whose `.appframes/_canonical/whitelist.toml` will not load, with the reason and the file to fix. The gate reads that file before any frame runs and refuses every push to the repo if it cannot, while the pusher sees only a bare `rejected` - typically a stale entry naming a frame or linter that was removed. The entries themselves are on [Stats](/stats) and [Policy → Whitelist](/policy?tab=whitelist); `nimblegate gateway doctor` also prints each repo's whitelist status with its entry count.
- **Repo connection** (when `--repos-root` is set): one-line summary of whether every registered repo has the files the gateway needs to accept pushes and relay them upstream (bare repo, `gateway.toml`, `appframes.toml`, and a credential when the upstream is HTTP). Green :icon-ok: = all repos connected. Orange :icon-warn: = N issue(s) across M repo(s), with the blocking count broken out when non-zero. Click through to [/repos](/repos) for the per-issue Repair buttons. Suppressed when reposRoot isn't configured because the check needs both roots to detect missing bares.
- **Gate scans**: "every push in the last 24h was scanned", or the pushes the gate could not evaluate in the last 24h - a full staging filesystem, an unwritable scan dir, a tree over `max_tree_bytes`, or a frame run past `scan_timeout`. Under enforcement those pushes were rejected; in observe mode they were relayed **unscanned**, and this line is the only place that says so.
- **Gateway config** (only when something is wrong): a `[gateway]` setting that parses fine but has no effect - written without a `[gateway]` header, under another section, or into a repo's own `<policy-root>/<repo>/gateway.toml`, which shares its filename with the machine-level file one directory up but holds per-repo policy instead. Also shown when the file fails to parse. The message names the key, the file it was found in, and where it belongs.

## Services

- **Dashboard service**: PID + uptime of the web UI. Restarting the systemd unit zeros this.
- **Daemon loop**: drain worker that empties the notification queue. The "last successful drain" is the freshest `DeliveredAt` across every repo's audit log; a fresh box reads as "no successful drain yet" until the first notification lands.
- **Maintenance**: periodic self-cleanup loop. Shows the interval, last sweep time, next sweep time, and per-task summary lines (auth-session prune, /tmp orphan cleanup, deadletter retention). Per-repo `git gc` details collapse behind an expandable "per-repo gc" section. The sweep also trims old audit accept records and events; see [Events](/events) for `maintenance-*` entries. Configured in `<policy-root>/gateway.toml` `[maintenance]`; on and weekly when that section is absent, off with `enabled = false` or when `--repos-root` isn't set. See [Hardening the gateway: maintenance loop](https://nimblegate.com/docs/server-hardening#maintenance-loop-what-it-touches) for what each task touches. If the leftover scan-folder cleanup fails with a filesystem error ("bad message", "structure needs cleaning" or an I/O error), the line says so and the rail's Health badge counts it: the disk has damage that blocks cleanup, so back up and run `e2fsck` on that filesystem.

## Resources

- **Disk, policy root**: bytes available on the policy-root filesystem. Green :icon-ok: = ≥10% free; orange :icon-warn: = below the 10% threshold. The gateway needs disk for queue + state + audit log, so this is worth glancing at before you find out the hard way.
- **Scan staging** (when `--repos-root` is set): where pushed trees are extracted for scanning, and free space on **that** filesystem - which is not the policy root's once `[gateway] scan_tmpdir` points elsewhere, and is the mount that decides whether a push can be scanned at all. Shows the effective path, notes when it came from `scan_tmpdir`, and says "created on first push" before any push has made it. Orange :icon-warn: means either under 10% free, or that the configured directory could not be created and staging fell back to `$TMPDIR` - tmpfs on most distributions, so trees are being staged in RAM, which is what setting `scan_tmpdir` was meant to avoid. Check [/events](/events) for the `scan-staging-fallback` entry naming the path and the reason.
- **Memory pressure**: the share of wall-clock time tasks spent stalled waiting on memory, read from the kernel's PSI counters (the container's own figure when running under a memory limit, the host's otherwise). Green :icon-ok: below the thresholds; orange :icon-warn: at `some` >= 10% or `full` >= 5% over the last 10 seconds, which means tasks are already waiting and the OOM killer is the next event if it keeps climbing - add RAM, cap push concurrency, or reduce the frame load. Free-memory numbers cannot tell you this: a box with little free memory and no reclaim stalls is healthy, and one with headroom that reclaims constantly is not. Reads "unavailable" on kernels before 4.20, builds without `CONFIG_PSI`, and distros that keep it behind the `psi=1` boot flag - that means no data, not a clean bill of health.

## Notifications (last 24h)

Two success-rate bars over notifications attempted in the window:

- **Webhook delivery success**: your receiver returned 2xx.
- **PR comment success**: the upstream API (Gitea / GitHub) accepted the comment.

Watching them separately catches per-side failures: webhook 100% but comments 0% usually means the upstream token is expired or lacks a permission; the reverse means your webhook receiver is down.

## Notification queue per repo

One row per registered repo:

- **Queue**: records waiting to drain. Non-zero is normal during a delivery storm; persistently high means the receiver is slow or broken.
- **Last delivery**: when this repo's queue last delivered successfully.
- **Relay**: the repo's last relay to its upstream.
- **Deadletter**: permanently-failed records parked aside so they don't clog the queue. Non-zero gets an **Investigate** button.

## Diagnostics tab

The same preflight `nimblegate gateway doctor` prints; nothing here changes state. It is config-only by default, for speed; **Run live checks** also dials the SSH gate and tests upstream auth, a few seconds per repo. Gateway-wide lines (install type, version, dashboard bind host, authorized keys, relay retry) come first, each with the fix when something is off. Then one block per repo: bare repo, relay access, object validation, upstream URL and credential, gated refs, frames, whitelist, notifications, last push and relay. **Connect a dev machine / agent** under each repo gives the exact remote URL to use.

## What deadletter means

A record is moved to `pr-comment-deadletter.jsonl` after the repo's `delivery.max-attempts` (default 20) failed attempts, or at once on a permanent error: an upstream or webhook 4xx such as 401/403/404 (a GitHub rate-limit 403 is still retried), an upstream with no adapter, or an undecodable response. The daemon stops retrying it, so a single broken config doesn't bury the queue. **Investigate** lets you inspect the record + the last error; fix the root cause (Auto-PR · Setup) and the next pushes drain normally.

## Common gotchas

- A long "last delivery" with zero queue depth just means nothing has been rejected recently; it's not an alarm.
- Deadletter doesn't shrink until the maintenance loop prunes entries older than `[maintenance.deadletter] retention` (default 30 days). Once you've fixed the root cause, use **Retry now** on Auto-PR → Repos to re-queue them.
- Disk-free is measured at the policy root, not `/`. A separate volume for `/srv/gateway` is a sensible deploy choice.

For depth: [Notifications: operations](https://nimblegate.com/docs/notifications#operations).
