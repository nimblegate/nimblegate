# Feed

Every push the gateway judged, newest first, one row per push, grouped by day. The columns: **time**, **repo / branch**, **commit**, **BLOCK** and **WARN** counts, **findings**, **PR comment** and **decision** (accept, reject, or observed for a repo in observe mode).

## Filtering

- **Repo**: the drop-down in the filter bar (or the repo selector at the top) narrows to one repo.
- **only rejects** and **last 100** narrow what is loaded.
- **Search** filters the loaded rows as you type, matching anything in the row, its details included.
- **BLOCK / WARN / INFO / clean** chips show or hide rows by their worst finding.
- The feed refreshes itself (every 5 s by default, set in [Settings → Display](/settings?tab=display)), and holds while a details popover is open. Day grouping can be switched off there too.

## Reading a row

- **Commit**: the short SHA opens the commit on your git host in a new tab, or copies the full SHA when no web address is known. Set that up under [Settings → Commit links](/settings?tab=links).
- **BLOCK / WARN counts and findings**: click any of them for the details popover: every finding grouped by severity and frame, with file:line and the reason.
- **linter tag**: the finding came from a linter configured in this gateway's policy, not a stdlib frame. Configured linters share the `app-correctness/` namespace with real frames, have no frame page, and stop existing when the config drops them - which is why a stale whitelist entry naming one can reject every push. The tag is stamped when the push is judged, so old rows stay accurate.
- **suppressed**: hits that did not affect the decision, listed in the popover: **whitelist** (exempted by the gateway whitelist; the reason lives on the repo's [Policy](/policy) page) or **marker** (an `appframes:disable` marker this push added - the pusher switched the rule off there). A push with only suppressed hits shows "N suppressed" in the findings column.
- **loop N/M**: this push opened or continued a fix-loop on the upstream PR; N is the attempt, M the limit. The popover says which bot it waits for, or that the loop gave up, and with `--allow-edits` has **Reset loop**: it deletes the per-PR state, so the next push to that PR starts at attempt 1. It does not remove comments already posted.
- **overlap**: this accepted push changes files another open branch also changes. Hover for which; click for [Overlaps](/overlaps). Enforce-mode repos only, never shown to the pusher.
- **PR comment**: what happened to the comment for a rejected push - **PR comment** (posted), **queued** (waiting, for example in a loop's comment pause), **failed** (gave up; see [Auto-PR](/auto-pr) for the error and Retry now), **dropped** (a later update replaced it before it was posted, for example a clean push closing the loop) or **unknown** (left the queue with no recorded outcome). Hover for the detail.
- **No PR comment**: in the popover of a rejected push for a repo whose notifications are off; **Enable** opens its configuration. The default is off, so this is the reminder that the auto-PR loop will not fire until you enable it.

## Common gotchas

- Findings show the policy as it was when the push arrived; later policy changes do not rewrite old rows.
- **Reset loop** only helps a wedged loop; most loops end on their own when the agent fixes and pushes again.
- No PR comment pill does not mean notifications are off: pushes from before the rail was enabled, and accepted pushes, have none.
- On a narrow screen the column headings, commit and counts are hidden; findings and the PR comment move to their own lines, and the details popover still has everything.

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

To keep a permanent copy, use **JSONL** (faithful to the on-disk format)
or **Export CSV** (spreadsheet-friendly) in the filter bar. Export before lowering
`reject_retention` if you want an archive of older rejects.
The export follows the repo and **only rejects** filters and covers all time;
the search box, status chips and **last 100** are not applied, so clear the
filters for a full archive.
