# Feed

Live decision stream: one row per push the gateway has handled. The table has four columns: **time**, **location** (repo + ref + SHA), **status** (decision + notification + findings + loop), and a narrow **reset** column for active-loop controls.

## Key actions

- **Filter by repo**: use the repo dropdown at the top right; all-repos shows everything.
- **Click a row**: expands to the full finding list with file:line + rule ID + reason for each fired frame.
- **Watch live**: the feed refreshes automatically (interval set in [Settings → Display](/settings?tab=display)); new pushes appear at the top.

## Status-column elements

The status cell stacks information vertically. Each push always shows the decision; the rest are conditional.

- **:icon-accept: accept / :icon-reject: REJECT**: top-line outcome.
- **Notification chip**: appears when the notification rail was engaged. :icon-notif: delivered / :icon-pending: queued / :icon-warn: deadlettered / dropped (superseded by a clean push before delivery) / unknown (left the queue with no recorded outcome). Hover for the message.
- **Findings list**: one pill per fired frame: `BLOCK security/no-private-keys-in-repo`. Click any pill to expand its reason. The pill color matches severity.
- **linter tag**: a small outlined `linter` tag beside a finding means the verdict came from a linter configured in this gateway's policy, not from a stdlib frame. It matters because configured linters are namespaced under `app-correctness/` alongside real catalog frames, so the ID alone cannot tell them apart - and a linter has no frame documentation and stops existing the moment the config drops it, which is what makes a stale whitelist entry naming one reject every push. The tag is stamped when the push is judged, so old rows stay accurate after a linter is removed. It appears on suppressed pills too - on a repo whose corpora are broadly whitelisted, a linter's hits may never survive as findings, and that is exactly where knowing the source matters.
- **N suppressed pill**: the hits the gateway whitelist exempted on this push, collapsed behind a count so a repo with broadly whitelisted corpora does not stretch the row. Click it for the list: severity, frame, file and matched label per entry. It is drawn outside the BLOCK/WARN geometry, dashed and muted, because it did not affect the decision - the push was judged as if these hits never fired. The operator's reason for the exemption lives in the whitelist itself, on the repo's Policy page. Suppressions are recorded on every push, so a whitelist entry can never quietly stop mattering.
- **:icon-loop: N/M @bot pill**: appears when this push opened or continued a fix-loop on the upstream PR. The pill mirrors the BLOCK/WARN geometry so the row stays compact; `N` is the current attempt, `M` is the configured max.
- **commit SHA chip** (next to the branch): opens the commit on your git host in a new tab, or copies the full SHA on click when no web address is known. Set that up under [Settings → Commit links](/settings?tab=links).
- **overlap pill**: this accepted push changes files that another open branch also changes. Hover for which branches and how many files; click to open [Overlaps](/overlaps). Enforce-mode repos only, operator-side only.
- **no PR comment: notifications off [Enable]**: appears on a rejected push for a repo that has an upstream but the notification rail switched off, so no PR comment was posted. The default is off, so this is the reminder that the auto-PR loop won't fire until you enable it; the link opens the per-repo config. Operator-side only - the agent that pushed never sees it.

## Reset column

When a row has an active or exhausted loop and the dashboard runs with `--allow-edits`, the rightmost column shows a small **Reset** button. Clicking it confirms then deletes the per-PR state file. The next push to that PR starts fresh at attempt 1/N with the default bot. It does **not** clear notifications already sent to the upstream.

## Common gotchas

- Findings show against the policy as-of when the push started; later policy changes don't backfill the row.
- The Reset button is only useful when a loop is wedged; most loops drain on their own as the agent fixes and re-pushes.
- Notification chip absence ≠ the rail is off. Pushes that landed before the rail was enabled won't have it; only newly-rejected pushes get the chip.

For depth: [How it works](https://nimblegate.com/docs/getting-started#the-mental-model) · [Notifications and Auto-PR](https://nimblegate.com/docs/notifications).

## History: paging, retention, and export

The feed shows the newest decisions first and auto-refreshes every few seconds.
To look further back, use **Load older** at the bottom - it pages back through
retained history.

History does not grow forever. The maintenance loop trims old records on its
interval (`[maintenance]` in `<policy-root>/gateway.toml`, weekly by default):

- **Accept** records are kept for `[maintenance.audit] accept_retention` (default `720h`, 30 days).
- **Reject / observed** records are kept for `[maintenance.audit] reject_retention` (default `0`: forever)
  - the gateway never auto-deletes evidence of a blocked push unless you set it.
- The gateway-wide event log is trimmed at `[maintenance.events] retention` (default `720h`, 30 days).

Unreadable log lines are never dropped by trimming.

To keep a permanent copy, use **Export JSONL** (faithful to the on-disk format)
or **Export CSV** (spreadsheet-friendly) in the filter bar. Export before lowering
`reject_retention` if you want an archive of older rejects.
The export follows the repo and **only rejects** filters and covers all time;
the search box, status chips and **last 100** are not applied, so clear the
filters for a full archive.
