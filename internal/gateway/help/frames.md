# Frames

Read-only browse view of every stdlib frame nimblegate ships. Use this page to discover what's available; use [Policy](/policy) to actually turn frames on or off per repo.

## Layout

One table of every frame (ID, what it catches, default severity), grouped by axis with a frame count per group, and within each axis by sub-bucket:

- **Core**: the universal floor (git, commands). Applies to every repo.
- **Domain**: conceptual coverage you opt into (App Correctness, Database, Documentation, Encoding, Filesystem, HTML, Network, Security). App Correctness holds the agent-shortcut checks: skipped or placeholder tests, test-only code paths, no-op test commands, CI that ignores failures, blanket lint disables.
- **Platform**: what the project deploys to. Cloudflare's sub-buckets (Pages, D1 and so on) follow it.
- **Framework**: what the project is built in. An axis with no frames yet is left out.

## Key actions

- **Filter frames**: the search box narrows by frame ID or the text of what it catches, as you type.
- **BLOCK / WARN / INFO** chips show or hide frames by default severity; the count next to them says how many are shown.
- **Click a frame ID**: opens its detail page: severity, tier, what it catches, override markers and the full documentation.

## Frames vs Policy vs Custom linters

- **Frames** (this page) is the read-only catalog of every stdlib frame. Always shows everything that exists.
- **[Policy](/policy)** is the per-repo selection: which frames actually run when pushes hit this repo, with optional severity overrides per frame.
- **Custom linters** live on the [Policy](/policy) page's Custom linters tab; they're repo-scoped regex rules authored from the dashboard. They do NOT appear in the Frames browse tree (this page is stdlib only).

For why frames vs linters exist as separate categories: see the comparison table in the [Policy](/policy) page's help sidepanel.

## Common gotchas

- A frame's default severity (BLOCK / WARN / INFO) ships from the frame's frontmatter but can be overridden per-repo on [Policy](/policy).
- On a narrow screen the table scrolls sideways inside its panel.

For depth: [Frames and kits](https://nimblegate.com/docs/frames-guide) · [Frame reference](https://nimblegate.com/docs/frames/).
