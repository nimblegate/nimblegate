# Auto-PR

When the gateway rejects a push, it posts a structured comment on the upstream PR **and** fires a webhook with the same JSON payload. Agents listening on either rail (Claude Code, Cursor, Copilot, custom CI) see the rejection in machine-parseable form and can fix it themselves: the headline value moment.

Four tiles sit above the tabs: **open loops**, **comments settled** in the last 24 hours, **queue** (comments waiting to deliver) and **deadletter** (comments that gave up). If a repo's comments are failing, a warning above the tabs shows the upstream's error and a hint (for example which token permission a 403 needs), on every tab except Activity. The tabs are **Loops** (with its count), **Repos**, **Activity** and **Setup**.

## Loops

PRs an agent is currently fixing, most attempts first. Each row shows:

- **Pull request**: the repo and PR number.
- **Attempt**: one step per attempt up to the limit (`max-attempts`, default 5), the current one highlighted, plus N/M.
- **Talking to**: the bot the gateway is mentioning, e.g. `@cursor-bot`.
- **State**: waiting for the agent's fix; **comments paused until HH:MMZ** while a cooldown holds comments (pushes are still gated); or **exhausted, needs a person** once the limit is reached.
- **View PR**: opens the gateway's comment on the upstream PR.
- **Reset** (with `--allow-edits`): deletes the per-PR state, so the next push starts at attempt 1. Use it when a loop is wedged; exhausted loops can be reset too.

The filter box above the list narrows by repo or PR number.

## Repos

One row per registered repo:

- **Status**: `enabled` or `off` (`[notification] enabled` in `gateway.toml`).
- **Webhook**: the configured receiver's host only; the secret is never shown.
- **Queue / Deadletter / Loops**: current counts; non-zero ones are highlighted.
- **24h settled**: comments that left the delivery queue without being deadlettered, over all attempts, in the last 24 hours. Settled is not the same as commented: a rejection on a branch with **no open PR** skips the comment by design and fires only the webhook, and settles the same way. To confirm a comment reached a PR, open the PR. **· N dropped** counts comments a cooldown held and a later update then replaced; that is the loop working, not a delivery failure.
- **Edit**: opens the Setup tab for that repo.
- **Retry now** (with `--allow-edits`, when Queue or Deadletter is non-zero): resets the retry backoff and re-queues deadlettered comments, so they deliver on the next poll. Use it after fixing a wrong or expired upstream token instead of waiting out the backoff.

## Activity

Notification events across all repos in the last 24 hours, rejections and the resolutions that close their loops, each with time, repo, branch, outcome and frame, and **View in feed**:

- **delivered**: the rejection's webhook and comment landed.
- **resolved**: a clean push closed the loop; the comment turned ✅ and the loop cleared.
- **queued**: waiting in the queue.
- **deadlettered**: gave up; see the warning above the tabs and Health.
- **dropped**: replaced by a later update (for example a clean push) before it was delivered.
- **unknown**: left the queue with no recorded outcome.

## Setup

**Prerequisite - gate the PR branches.** The loop only fires on a *rejected* push, and only gated refs are checked. Agents work on feature branches (often git worktrees) and open one PR per branch, so set the repo's **protected refs to `refs/heads/*`** (Repos → the repo → Edit policy → **Edit repo settings**). The default `refs/heads/main` gates only `main`, so feature-branch pushes never trigger the loop.

Per-repo form for `[notification.*]` in `gateway.toml`. The **Repo** selector at the top picks the repo (**Manage repos** opens [Repos](/repos)); the form maps 1:1 to the TOML keys. **Save** writes it; **Reset section to defaults** puts the whole `[notification]` section back to its defaults. The rotation, guardrail and delivery sections are collapsed by default.

Top-level toggles:

- **Enable notifications for this repo**: the master switch.
- **Also send notifications in observe mode**: pre-checked in this form (the file default is off). When on, an observe-mode push that would have been blocked posts the PR comment and fires the webhook as `push.observed`; the push itself is still relayed.

Webhook section:

- **Webhook URL**: your receiver endpoint.
- **Also send overlap events**: opt-in. Besides rejections, the webhook also gets a `push.overlap` event whenever an accepted push in enforce mode changes files that another open branch also changes, so whatever runs your agents can react while the work is in progress. It goes to the webhook only (no PR comment) and needs a Webhook URL. See [Overlaps](/overlaps).
- **Auth mode**: HMAC-SHA256 (recommended) / Bearer / None.
- **Secret**: signing key or Bearer token, hidden until you click **Reveal**. **Generate random** fills in a fresh 32-byte hex value. HMAC mode requires a non-empty secret or save will fail.
- **Auth header**: optional override; defaults to `X-Nimblegate-Signature` (HMAC) or `Authorization` (Bearer).

PR comment section:

- **Default mention**: which bot to @-tag in the sticky comment, e.g. `@nimblegate-bot`.
- **Auto-tag PR assignees + reviewers**: pulls names from the upstream PR. Unticked, no assignees or reviewers are tagged.

**Multi-bot rotation (opt-in)**: when one bot can't fix the issue, fall through to the next:

- **Bots (ordered)**: one per line.
- **Attempts per bot**: how many tries before rotating.
- **Rotate immediately on same finding**: skip remaining attempts if the same fingerprint reappears.
- **Fallback human**: who to @-tag once all bots are exhausted.

**Loop guardrails** (usually leave these alone):

- **Max attempts**: global ceiling per PR (default 5).
- **Cooldown threshold count / window**: N attempts inside the window triggers cooldown.
- **Cooldown duration**: how long the rail stays quiet after cooldown trips. The sticky PR comment is edited once to say comments are paused, why, and until when, so the PR does not look stalled.

**Delivery**: webhook/comment retry shape for this repo's records:

- **Max attempts**: total attempts before deadletter (default 20). A permanent error (upstream or webhook 4xx, except a GitHub rate-limit 403) deadletters at once.
- **Backoff schedule**: comma-separated durations, e.g. `1m, 5m, 30m, 2h`.

## Common gotchas

- HMAC mode without a secret will refuse to save. Either Generate one or pick a different auth mode.
- Overlap events arrive at the same URL with the same auth as rejections, so a receiver must check the payload's `event` field before acting: `push.overlap` is not a rejection. They are not listed in the Activity tab (the [Overlaps](/overlaps) page shows them), but one waiting to be delivered does count in the repo's queued / deadletter numbers, since it travels through the same queue.
- The webhook URL and secret are read at delivery time, so queued records retry against the new values on the next drain. Deadlettered records need **Retry now**.
- The webhook fires even when the comment side fails, and a retry can POST the same `event_id` again: receivers should dedupe on `event_id`.
- **Reset** deletes the per-PR state file; the next push starts attempt 1/N with the default bot. It does **not** clear notifications already sent to the upstream.

For depth: [Notifications and Auto-PR](https://nimblegate.com/docs/notifications) (operator guide) · [Upstream adapters](https://nimblegate.com/docs/adapters) (adapter-author guide).
