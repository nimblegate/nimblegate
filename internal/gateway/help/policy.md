# Policy

Per-repo rule selection. The context bar at the top holds the **Repo** selector (**Manage repos...** opens [Repos](/repos)), the repo's mode with what it means, and **Next push**: the BLOCK and WARN counts the latest pushed code would get under the current policy, with **Show findings**. Below it are four tabs: **Frames** (with the number enabled), **Custom linters**, **Whitelist** (with its count) and **Time estimates**. Switching tabs keeps your repo; switching repos keeps your tab.

> **Observe vs enforce.** This page sets *which* frames run and at what severity, but whether a finding actually **blocks** a push depends on the repo's **mode** (shown in the context bar, set when you register the repo). In **observe** mode every finding, even BLOCK-severity, is recorded but the push is relayed anyway: nothing is rejected. Switch the repo to enforce (**Switch to enforce** in its ··· menu on [Repos](/repos), or `observe = false` in its `gateway.toml`) for BLOCK frames to actually stop a push.

## Next push preview

For the selected repo, **Next push** in the context bar states what the gate would do if the latest pushed code were pushed again under the current policy: "With this policy, the next push would: block X, warn Y", plus an expandable list of findings (severity, frame, file:line, label). It is the gate's own evaluation, not an estimate: the latest commit of the default branch (or, when the gate does not check that branch, the most recently committed gated branch) is extracted and checked with the same frames, gateway-held whitelist, `[scan]` settings, linters, size cap and scan timeout the pre-receive hook uses. The page opens at once and the counts fill in when the check is done, also after each frame toggle; **Show findings** opens the list. The dashboard checks every repo in the background every 30 seconds, so after a push or a policy change the result is usually ready before you open the page; results are cached per commit and policy, so an unchanged repo is not rescanned. A repo with no pushed code yet says so instead.

- **Whitelist this**: each BLOCK row offers a one-line reason box. Submitting adds an exact-path entry (that one file, that one frame) to the repo's gateway-held whitelist, the same file the gate reads, and logs a `whitelist-add` event. The reason is required; paths with globs, `..` or line breaks are refused (use the Whitelist tab for patterns). Only on a dashboard started with `--allow-edits`.
- **Apply recommended** and the kit **Apply** buttons open a confirm view first. It shows block and warn counts now and after applying, with findings the change adds marked **new**. Nothing is written until you press **Apply**.
- **Switch to observe**: when the repo enforces and the change would make the next push fail, the confirm view also offers **Apply and switch to observe mode**. It is never pre-selected; pressing it puts the repo in observe mode (logged as a `set-observe` event) before the policy is written, so the next push is recorded instead of rejected while you fix or whitelist the findings.

## Frames

Which frames run against pushes to the repo. A frame is on if and only if its ID appears in `[frames] enabled` in the repo's `appframes.toml`.

- **Kits**: one card per kit (Core, Web app, Cloudflare Pages project, Cloudflare Workers project, Security strict, Encoding strict, Agent shortcuts), each with how many of its frames are on and what it is for. **Preview and apply** opens the confirm view described above; an applied kit shows **applied** and **Clear**. Kits stack.
- **New custom kit**: save your own named selection for one-click reuse later; custom kits get cards too.
- **New kit frames notice**: when a newer nimblegate adds frames to a kit this repo applied, a notice lists them. Nothing is enabled on upgrade. **Preview and add** opens the confirm view and enables only the new frames (frames you switched off yourself stay off); **Dismiss** hides the notice until a later version adds more. The Repos page shows a badge and Health a line for every repo with such frames.
- **Frames table**: every frame, grouped by axis (Core, Domain, Platform, Framework) and sub-bucket, with a toggle, what it catches, its severity and its hits in the last 30 days. Each group says how many of its frames are on and has **Turn all off** (or on). **Filter frames** narrows the table as you type; **enabled only** hides the frames that are off.
- **Severity**: each enabled frame's severity is a selector (BLOCK, WARN or INFO). Changing it overrides the frame's own severity for this repo only, saved as `[frames."<id>"] severity` in the repo's `appframes.toml`, logged as a `frame-severity` event, and applied from the next push; the Next push counts update at once. An overridden selector has a dashed border and its tooltip names the frame's own severity. A frame that is off has its selector greyed out; switch it on first. Read-only dashboards show the severity as a label, with **override** next to an overridden one.
- **Unknown entries banner**: when `[frames] enabled` holds entries that match no frame (a typo, a renamed frame, or the removed `@group` syntax), a warning lists them. Each push then records a `policy/unknown-entries` WARN; if no entry matches anything, the policy enables no checks and every push to a gated ref is rejected until it names a frame. For `@group` entries, `nimblegate lint` shows the kit to apply.

## Frame vs custom linter: which to use

| Aspect | Frame (stdlib) | Custom linter (UI-authored) |
|--------|----------------|------------------------------|
| Lives at | `internal/stdlib/frames/*.md` + Go check fn, compiled into the binary | `<policy-root>/<repo>/` config, gateway-managed |
| How to add | Markdown + Go + PR + deploy (hours-to-days) | Fill the form on this tab and submit (seconds) |
| Can express | Anything Go can do: parse JSON, walk git history, check semver, run helpers | Glob + regex line-match, single file at a time |
| Scope | Stdlib: every repo that enables it via kit or individual tick | This repo only, invisible to others |
| Trust model | Code-reviewed before merge, immutable at runtime, deploy via passphrase-gated admin SSH | Operator-authored, dashboard can edit, gated by dashboard auth |
| Triggers | pre-commit, cli, git-wrap, pre-receive (per frontmatter) | Pre-receive on the gateway only |
| Severity | Frontmatter default, operator-tunable | Form default, operator-tunable |
| Audit + whitelist | Same path | Same path |
| Disable markers | `appframes:disable <id>` in source / commit msg | Not supported today |
| Preview before saving | No (you wrote the code) | Yes: runs against the materialized HEAD |
| Versioning | git log on the nimblegate repo | What's in policy right now |

**Rule of thumb:** if the check is "warn if `<regex>` appears in any `<glob>` file," it's a linter. If it needs more than line-by-line regex (parsing a config file, walking tree state, calling out to git), it's a frame and goes through the PR path. The PR friction is the trust-model feature: frames are immutable at runtime so the dashboard process can't rewrite the policy it enforces.

To author a linter, switch to the **Custom linters** tab. Frames tab manages frames; Linters tab manages linters; the comparison above helps you pick the right tab before you start.

## Custom linters

Repo-scoped regex rules authored from the dashboard, with no Go code, no rebuild. Useful for codebase-specific patterns that aren't in the stdlib catalog (in-house anti-patterns, deprecated SDK calls, house-style violations).

The form has a **Start from a pattern** dropdown above the inputs: a small library of vetted starter regexes (URLs in source, TODO markers, AWS / Stripe / GitHub / OpenAI key shapes, JWT shape, localhost references, debug-log leaks, hardcoded IPv4). Picking a starter auto-fills name + globs + regex + severity; refine the regex with your agent (paste it into Claude Code / Cursor and ask "this catches X, can you tighten it to also catch Y") then come back and **Preview** to see what it would have flagged on the latest push. Starters are starting points, not finished checks: operators are expected to tighten globs and regex per repo before saving.

The form takes:

- **Name**: lowercase letters / digits / dashes, e.g. `internal-secret`.
- **File patterns**: comma-separated globs matched against the file name or its repo path, e.g. `*.go, src/*.ts` (`**` is not special here).
- **Regex**: the pattern that flags a finding.
- **Severity**: `WARN` (default), `INFO`, or `BLOCK`.

Two buttons:

- **Preview**: runs the regex against the latest push so you can see what it would have flagged before saving.
- **Add check**: persists the rule into the repo's policy.

Each existing custom linter shows its name + patterns + regex + severity dropdown + an on/off toggle + delete. Read-only entries (subprocess / built-in linters) show a severity tag instead of editable controls.

## Whitelist

The per-repo silenced findings: `file:line` + frame ID + reason. Survives frame disables (separate list, not a frame setting). New entries land here from **Whitelist this** in the Next push findings, or from the Whitelist button on Stats → Recurring findings.

- Exact paths match one file. Globs (`*` / `**`) match many; the path-input scope hint warns when your pattern matches more than one file.
- **Remove**: deletes the entry; the next push that hits this file:line will re-fire the frame.
- Notification settings are on [Auto-PR · Setup](/auto-pr/config).

## Time-prevented estimates

Per-tier hours-per-hit values that weight the [Stats](/stats) "time saved" estimate. One number box per frame tier (1-6); a tier left at its built-in value is marked **default**, an edited one **override**. These are a reporting model only - they do **not** affect gating or relay. Set them per repo if your team's real debugging costs differ from the conservative defaults: Tier 1 = 4h, Tier 2 = 2h, Tier 3 = 0.5h, Tier 4 = 0.25h, Tiers 5 and 6 = 0.1h. Saving writes the `[time-estimates]` section into the repo's `appframes.toml`.

## Common gotchas

- Toggles take effect on the **next push** to this repo; already-in-flight pushes use the policy that was loaded when the push started.
- Disabling a frame doesn't remove its whitelist entries; they sit dormant until you re-enable it.
- Custom linter names must be unique per repo; duplicate names rejected.

For depth: [Frames and kits](https://nimblegate.com/docs/frames-guide) · [Frame reference](https://nimblegate.com/docs/frames/).
