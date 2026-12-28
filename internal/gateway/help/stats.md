# Stats

What the gate caught and the time it saved, for one repo (the repo selector at the top) or all repos. Two tabs: **Time saved** and **Recurring findings** (with its count).

## Time window

The buttons at the top right: **24h**, **7 days**, **30 days** or **all time** (default). They apply to both tabs.

## Time saved (default tab)

- **Actually prevented** (the large figure): estimated debugging, review or rollback time from the distinct blocking findings on pushes the gate rejected. Hours per finding come from the frame's tier, or a repo's `[time-estimates]`; re-pushing the same finding does not count twice.
- **Modeled**: the same estimate for blocking findings on pushes that observe mode let through - what enforcing would have caught.
- **Tiles**: pushes (accepted and rejected), rejected pushes, findings (and from how many frames), and whitelist entries.
- **Charts**: pushes per day (7 days for the short windows, 30 otherwise) and the frames with the most findings. Each has **Show as table**.
- **Per repo**: pushes, rejected, prevented and modeled hours, and whitelist entries per repo; the whitelist count links to [Policy → Whitelist](/policy?tab=whitelist).
- **Per-frame breakdown**: rejected and observed counts, hours per finding and where that value came from (`source`: a repo's `[time-estimates]` or the stdlib default), and actual and modeled hours per frame.

## Recurring findings

Each distinct finding (repo, severity, frame, where, how often seen, last seen), most often seen first. **Whitelist** opens a small form:

- **Path**: pre-filled from the finding; a hint says when your pattern matches more than one file.
- **Reason (required)**: why this is not a real finding.
- **Review** shows exactly what the entry would exempt; nothing is saved until you confirm there.

Whitelist entries themselves - frame, path, reason and **Remove** - live on [Policy → Whitelist](/policy?tab=whitelist). Without `--allow-edits` there are no Whitelist buttons.

## Common gotchas

- A repo with few rejected pushes shows small numbers; observe-mode repos show their figure under **Modeled**, not prevented.
- Per-frame hours-per-hit can be overridden per-repo; the per-frame breakdown's `source` column shows where the value came from.
- Whitelisting from a recurring row here and editing on [Policy → Whitelist](/policy?tab=whitelist) change the same file, so the count here updates either way.

For depth: [Audit log analyzer](https://nimblegate.com/docs/audit-analyzer).
