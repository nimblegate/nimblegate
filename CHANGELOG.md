# Changelog

All notable changes to nimblegate will be documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and
this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.9.1] - 2026-12-28

### Changed

- Auto-PR: during a loop cooldown the sticky PR comment is edited once to say
  comments are paused, which rule tripped and until when, instead of going
  silent. The Auto-PR Loops tab shows "comments paused until" for the loop.
- Auto-PR: the resolved comment keeps the loop's history: every commented
  attempt with the frames it hit, and the pushes whose comments a cooldown
  held. Comment tables escape their cells, and the comment shows when it was
  last updated.
- Auto-PR Repos tab: comments a cooldown held and a later update replaced are
  counted as "dropped" next to 24h settled, not as failures.
- Upstream errors keep the host's own message, and on GitHub the permissions
  the call needed, for example `HTTP 403: Resource not accessible by personal
  access token (needs: issues=write; pull_requests=write)`.
- Notification payload: `updated_at`, and loop state carries `paused_until`
  and `held_pushes`; attempts carry their frames
  (`docs/schemas/notification-1.0.json`; all optional, existing receivers
  are unaffected).

## [0.9.0] - 2026-12-28

A new dashboard. Every page is rebuilt on one set of components and one
stylesheet (`/static/gw.css`); the gate, relay and policy files are unchanged,
so upgrading is a binary or image swap. Bookmarks to `/` now open the
Overview; the push feed is at `/feed`.

### Added

- Overview home page: what needs attention, pushes today, relay and doctor
  status, the five most recently pushed repos, the last pushes with links to
  their commits, charts, open auto-PR loops, disk use and a live clock in the
  configured timezone.
- Left rail grouped into Configure and Insight, with a repo count and a Health
  badge that counts open problems; on a phone it becomes a menu.
- Policy: per-repo severity selector for every enabled frame in the frames
  table (BLOCK, WARN or INFO), written to the repo's `appframes.toml`, logged
  as a `frame-severity` event and reflected in the Next push counts at once.
  Overridden frames are marked, and their tooltip names the frame's own
  severity.
- Policy: one frames table with toggles and hits over 30 days, kit cards with
  enabled counts, a context bar with the repo's mode and Next push counts, and
  tabs with counts.
- Feed: fixed columns (time, repo and branch, commit, BLOCK, WARN, findings,
  PR comment, decision), search across every row, severity chips, and a
  details popover for findings, suppressions, fix loops and overlaps. The
  5-second refresh holds while a popover is open.
- Health: checks, tiles, meters and a notification queue table; a filesystem
  error during scan-folder cleanup is named as such, with the `e2fsck` hint,
  and counted in the rail badge.
- SSH key add and remove events are logged with the key fingerprint.

### Changed

- Repos as cards with their facts, a `···` menu for rarely used actions
  (sync, observe/enforce, archive), a toolbar and a filter.
- Stats, Auto-PR, Events, SSH keys, Settings, Reports, Overlaps, Frames and
  Health rebuilt on the shared components; the in-app help for every page
  describes the new layout.
- Thin theme scrollbars, wider page margins, content capped at 1600px. Tables
  scroll inside their panels and header rows wrap, so a narrow screen never
  widens the page.

### Fixed

- Feed showed dropped and unknown PR comments as "queued"; they now show as
  dropped and unknown.
- Stats tab link URLs are escaped.

## [0.8.3] - 2026-12-22

**Upgrading a bare-metal install:** copy the new
`deploy/gateway/nimblegate-relay.service` and
`deploy/gateway/nimblegate-dashboard.service` to `/etc/systemd/system/`, run
`systemctl daemon-reload`, then restart both services
(`systemctl restart nimblegate-relay nimblegate-dashboard`) after installing
the new binary. A relay service still running the old binary does not know
hardened mode, and the dashboard shows the option greyed out until it is
restarted.

### Added

- Hardened token mode, per repo: the upstream push token is handed to the
  relay service and stored readable by `nbg-relay` alone, so the `git` user
  that pushes land as, and the dashboard running as `git`, cannot read it.
  Switch on the Repos page's new Upstream tokens panel or with the new
  `nimblegate gateway tokens` command (tokens read from stdin). An optional
  comment-only token keeps PR comments working; without one they are off for
  that repo and `gateway doctor` says so. Sync from upstream goes through the
  relay service. Standard mode is unchanged and stays the default.
- Docker image: the relay service now runs as `nbg-relay` under s6, so pushes
  are relayed by that user instead of `git`, and failed relays are retried.
  Container startup keeps a hardened token with `nbg-relay` and makes repo
  config group-readable for it. Local-path upstreams keep relaying as `git`.
- A post-receive hook written without a relay socket now uses a running relay
  service at `/run/nimblegate/relay.sock`.
- `gateway doctor` shows each repo's last push: when, how long ago, and
  whether it was accepted, rejected or only observed - an unused repo is easy
  to spot.
- A failed upstream check now logs git's own message, for example
  `exit status 128: remote: Repository not found.`, instead of only the exit
  status (the relay service's log and `gateway doctor`). Credentials are
  redacted.
- Gateway: every `appframes:disable` marker a push adds is recorded like a
  whitelist exemption - rule, file, line, and whole-file or next-line form -
  in the feed's "suppressed" list (tagged `marker`), the audit record and the
  push notification. A marker arrives inside the push, written by whoever
  pushes, so it should not be the invisible way to switch a rule off. Markers
  already in the repo are not reported again.

### Fixed

- The dashboard no longer uses minutes of CPU an hour while a Feed page is
  open: the feed polls every 5 seconds, and each poll read every repo's whole
  audit log. It now reads only the end of each log, and reuses the last
  result while nothing changed (at most 60 seconds). On a small gateway this
  slowed pushes while a browser tab stayed open.
- The dashboard service unit also starts after the network is up, so it no
  longer fails once at boot with `bind: cannot assign requested address`
  when `--addr` names the gateway's own IP. Existing installs: copy the new
  `deploy/gateway/nimblegate-dashboard.service` and run
  `systemctl daemon-reload`.
- A push adding a line over 1 MiB (a minified bundle, for example) no longer
  hangs: the disable-marker scan stopped reading at the long line and then
  waited on `git diff` forever. Only the start of such a line is checked now (a
  marker must start its line), and the scan has a two-minute limit; past it the
  push goes on and the feed records `marker-scan-failed`.
- The relay service unit now starts after the network is up
  (`network-online.target`), so its first upstream check after a reboot no
  longer reports every repo as failing for a few minutes. Existing installs:
  copy the new `deploy/gateway/nimblegate-relay.service` and run
  `systemctl daemon-reload`.
- The feed's Export JSONL / Export CSV links now export what the repo and
  only-rejects filters select, instead of the whole log.
- A whitelist entry naming a frame or linter the policy does not define (a
  typo, a removed linter, or a local-only linter copied to the gateway) no
  longer fails the whole whitelist. Before, the gateway rejected every push
  to the repo and no exemption applied. The entry is now skipped and reported
  as a WARN, `policy/unknown-whitelist-entries`, on every push and in
  `nimblegate check`; `lint`, `whitelist list`, `gateway doctor`, the Policy
  page's Whitelist panel and the Health page list it as inactive. Malformed
  entries still fail loudly.

## [0.8.1] - 2026-12-17

### Added

- Gateway: a push that rewrites the history of a protected branch (main,
  master, and anything in `delete-protected-refs`) is rejected with
  `gateway/protected-ref-rewrite`. Before, the gate accepted it, its copy was
  rewritten, and the relay to the upstream failed without telling the pusher.

### Security

- Built with Go 1.27.5 (fixes in net/http, encoding/json and mime/multipart)
  and golang.org/x/net 0.65.0.

### Changed

- Docker image: runtime base is Alpine 3.25; the image's license label is
  `AGPL-3.0-only`.
- Dependencies: goldmark 1.8.8, x/crypto 0.62.0, modernc.org/sqlite 1.64.0.

### Fixed

- `git/no-force-push-main` doc listed `release/*`; the frame protects main,
  master, trunk, production and prod.

## [0.8.0] - 2026-12-05

### Changed

- nimblegate is now free and open source under the GNU AGPL-3.0
  (`AGPL-3.0-only`), replacing PolyForm Noncommercial 1.0.0. Releases up to
  0.7.11 keep their original license.
- Dashboard: Settings > About shows the AGPL license with a source-code link
  and a support link; the top-bar license badge is gone.

### Removed

- The commercial-license attestation: the About tab's Commercial license form,
  `POST /settings/license` and reading `<policy-root>/license.toml`. An existing
  `license.toml` is ignored and can be deleted.

## [0.7.11] - 2026-12-04

### Security

- **Post-quantum SSH key exchange only.** The Docker image's sshd now allows
  only `mlkem768x25519-sha256` and `sntrup761x25519-sha512`, so a push
  session recorded today cannot be decrypted later by a quantum computer.
  Clients need OpenSSH 9.0 or newer. `gateway harden-sshd` writes the same
  setting on a bare-metal host, naming only the exchanges that host's
  OpenSSH supports (an unknown name would stop sshd), and the cloud-init
  file sets the one Ubuntu 24.04 supports.
- **`harden-sshd` no longer locks out password-only admins.** Run as root,
  it refuses to turn password logins off while neither root nor the sudo
  caller has an authorized SSH key (`--allow-password-lockout` overrides).
  It also tells you to `systemctl restart ssh`: a reload fails under socket
  activation, the Debian and Ubuntu default.
- **The gateway says when old key exchange is still accepted.** `gateway
  doctor`, the Health page's live checks and the top of the SSH keys page
  read the exchanges sshd offers and warn, with the fix, while a classic
  one is still allowed.
- **Weak keys are marked.** The SSH keys page warns on DSA keys and RSA keys
  under 3072 bits, with an ed25519 replacement command. ed25519 is not
  flagged: OpenSSH has no post-quantum key type yet.

### Fixed

- The demo snapshot build no longer deletes a `.git` folder in its output
  directory.

### Added

- **One-line install.** `curl -fsSL https://nimblegate.com/install.sh | bash`
  installs the latest release on Linux or macOS after checking its SHA-256
  against the release's `checksums.txt`. Releases attach `install.sh`, and
  a release check runs it on Linux amd64, arm64 and macOS.

## [0.7.10] - 2026-11-28

### Security

- **Keys in large files are found.** `security/no-hardcoded-credentials` and
  `security/no-private-keys-in-repo` skipped text files over 1 MiB, so a key
  in a minified bundle passed. They now stream text files up to 64 MiB in
  1 MiB windows (memory stays near 1 MiB per file); a text file over 64 MiB
  gets a WARN instead of a silent skip.
- **Every key on a line is reported.** Both frames stopped at the first
  match on a line; a minified line with two keys reported one. Findings on
  lines over 1,000 characters name the column.
- **Keys in build output are found.** Under the default scan excludes, the
  two key frames now read `dist/` and `build/`, where a key inlined at build
  time ends up. A local `nimblegate check` reads there only the files git
  would commit; the gateway reads the whole pushed tree. A `[scan] exclude`
  that lists `dist` or `build` turns this off. Other frames still skip
  build output.

### Fixed

- The legacy OpenAI key pattern (`sk-` + 48 characters) no longer matches
  runs of joined words with no digits, such as the language-name tables in
  `golang.org/x/text`.

## [0.7.9] - 2026-11-27

### Security

- **Git aliases no longer hide a hook skip or a force-push.** An alias such
  as `alias.ci = "commit -n"`, one given with `git -c alias.ci=...`, or a
  `!git commit --no-verify` shell alias skipped the pre-commit hook without
  `git/no-bypass-pre-commit` seeing it, and the same held for force-push
  aliases. The verb is now resolved through aliases the way git does
  (`-c alias.*`, then the repo's config, following chains; never for builtin
  names, which git does not expand), and the strict shim and the shell
  function route any verb git knows as an alias to nimblegate. Strict-mode
  users: run `nimblegate shell install --strict` again.

Reported by @arhuman.

### Fixed

- The git-wrap frames read the command's arguments as given instead of
  re-splitting a joined string, so `git commit -m "fix -n handling"` is no
  longer blocked as `-n`.

## [0.7.8] - 2026-11-27

### Security

- **Secrets in earlier commits of a push are caught.** The gate checked only
  the final tree, but a push relays every commit it carries, so a key added in
  one commit and deleted in the next reached upstream history. The secret
  frames (private keys, credentials, possible-secret, `.env`, kubeconfig,
  terraform state, database dumps, plaintext passwords, client-env secrets)
  now also check the file versions the push's new commits hold and its final
  tree does not. The rejection names the commit and says to remove it from
  history. Commits the gateway already holds, including upstream history
  imported at registration, are not rescanned. Old versions are scanned in
  parallel chunks (`history_workers` under `[gateway]`, default half the CPUs,
  at most 4) within the existing `scan_timeout`; a new history too large for
  it is rejected as `push/history-too-large` with a push-in-parts hint, so
  nothing is relayed unscanned. Observe mode records and relays as before.
- **Dashboard:** "Reset loop" is only served with `--allow-edits` and always
  checks the CSRF token (in read-only mode any POST could clear loop state),
  and its forms now send the token. The login rate limit no longer trusts
  `X-Forwarded-For` unless the peer is listed in the new `--trusted-proxy`
  flag, so rotating that header no longer gives unlimited guesses. The
  `repo` parameter of `/auto-pr/config` is validated.

### Fixed

- **Auto-PR loop guardrails apply.** An exhausted loop no longer tags the bot
  (also not through the previous-attempts list), and the notification payload
  carries `loop.exhausted`. The cooldown is enforced: a reject during it is
  held and posted when it ends, or dropped if a fix lands first. An open loop
  follows `max-attempts` changes, and exhausted loops can be reset.
- **Auto-PR delivery:** a retried record no longer counts as another attempt;
  the webhook fires even when the PR comment fails; queue files are locked
  against the hook and dashboard rewriting them at once; the pre-receive hook
  attempts delivery inline (3 s cap) and the daemon retries; webhook URL and
  secret are read at delivery time, so fixing them and pressing "Retry now"
  works and the secret is not stored in queue files; `observe-pr-comments`,
  `include-pr-assignees` and per-repo `[notification.delivery]` settings are
  honoured; a 401/403/404 (including a token that may not read comments)
  goes to the deadletter at once instead of retrying for hours; "Retry now"
  reports requeue errors; the feed tells delivered from dropped records;
  GitHub and Gitea comment and PR lookups read past the first page.
- **Deadletter, audit and maintenance sweeps include registered repos**
  (their activation symlinks were skipped).
- **Scan-ignore:** `[scan] exclude-paths` and `.appframes-ignore` now also
  apply to custom regex linters, and a trailing-slash pattern (`sample-data/`)
  matches the directory.
- **Whitelist** entries stay active through their `expires` day.
- **`audit analyze`** counts each distinct non-whitelisted BLOCK finding once
  for time-prevented estimates and reports whitelisted ones separately.
- **CLI:** `enable` accepts project frame IDs and refuses wildcard and
  `@group` targets (`check` still expands existing wildcards, with a
  deprecation notice); `kits create` rejects unknown frame IDs; `lint` rejects
  unknown triggers and names markdown-only project frames, which `check` and
  the gateway report as one WARN instead of an error; `init` prints the right
  dashboard command.
- **The top bar's repo selector filters the Repos and Auto-PR pages** (it
  reset to "all repos" there) and the per-repo checks on Health's Diagnostics
  tab; Health's Status tab and Keys keep the selection.
- Dashboard help pages and the docs match what the code does.

## [0.7.7] - 2026-11-25

### Security

- **The upstream token no longer appears on any command line.** The relay,
  the 5-minute reconcile and the add/sync mirror passed the http(s) upstream
  credential to `git` inside the URL, where any local account on the gateway
  host can read it from the process list (`/proc/<pid>/cmdline`), defeating
  the privilege-separated relay. It now reaches git only through the child's
  environment, via a credential helper scoped to the upstream URL, so a
  redirect to another host gets nothing and no configured helper stores it.
  The request the upstream sees is unchanged. **If your gateway host has other
  local accounts, rotate your upstream tokens.** `gateway doctor` now warns
  when a repo relays through the relay service but its `credential` file is
  readable by more than the relay user (a credential saved from the dashboard
  is written as the dashboard's user).
- **Every `git commit` form that skips the pre-commit hook is caught.**
  `git/no-bypass-pre-commit` and the strict git shim matched only the exact
  words `--no-verify` and `-n`, so `-nm msg`, `--no-veri`,
  `git -C dir commit --no-verify` and `git -c core.hooksPath=... commit`
  skipped the hook unblocked and unlogged. One parser now reads the command
  the way git does: global options before the verb, bundled short flags,
  abbreviated long options. The same fix applies to `git/no-force-push-main`
  (`git -C dir push`, `-fu`, `--forc`, `+main` and `HEAD:main` refspecs) and
  `git/no-amend-pushed-commits`. Strict-mode users: run
  `nimblegate shell install --strict` again to regenerate the shims.

Both reported by @arhuman.

## [0.7.6] - 2026-11-19

### Added

- **`security/no-secret-in-client-env` frame (BLOCK).** Blocks server-only
  secrets given a variable name the framework copies into the browser bundle:
  `VITE_`, `NEXT_PUBLIC_`, `PUBLIC_` (SvelteKit, Astro), `REACT_APP_`,
  `EXPO_PUBLIC_` and `NUXT_PUBLIC_`. A gitignored `.env` does not help there:
  the build ships the value to every visitor. The key itself never reaches
  git, but its name does, so the push is stopped where code reads it
  (`import.meta.env.VITE_OPENAI_API_KEY`, `$env/static/public` imports) or
  config defines it (`.env.example`, Dockerfile `ARG`, CI and compose env).
  Only unambiguous names fire (`SECRET`, `PRIVATE`, `SERVICE_ROLE`,
  `PASSWORD`, `DATABASE_URL`, or an OpenAI, Anthropic, Resend, SendGrid,
  Twilio, Mailgun or Postmark key); publishable and anon keys, docs and tests
  never do, and values are never echoed. Part of the Core kit (now 21 frames)
  and every kit built on it.

- **New kit frames are shown after an upgrade.** When a release adds frames
  to a kit a repo applied, the Policy page lists them with **Preview and add**
  (the usual confirm view, enabling only the new frames) and **Dismiss**; the
  Repos page shows a badge and Health a line for each such repo. Nothing is
  enabled on upgrade, and frames you unticked yourself are never offered
  again. After upgrading to 0.7.6, repos with Core, Web app, the Cloudflare
  kits or Security strict show `security/no-secret-in-client-env` this way.

### Fixed

- **Changing a frame's severity, saving a custom linter or saving time
  estimates no longer wipes the repo's applied and custom kits,** and creating
  or deleting a custom kit no longer drops severity overrides, custom linters
  and time estimates. Each writer rewrote the whole policy file with only the
  sections it knew; both now keep the rest as it was.

### Security

- **Built with Go 1.27.4,** which fixes GO-2026-6859 in `net/http`.

## [0.7.5] - 2026-11-11

### Changed

- The Docker image's SSH banner is now a two-line hint ("if the next line says
  Permission denied, add this machine's public key on the gateway dashboard's
  SSH Keys page"). sshd shows it before authentication on every connection,
  so the old nine-line version printed "SSH key authentication required" and
  "Retry your push" above every successful push too.

## [0.7.4] - 2026-11-10

### Fixed

- **A policy whose entries match no frame no longer passes silently.** An
  `enabled` entry that names no frame (a typo, or the `@group` syntax removed
  in v0.1.0) was ignored, and a list where nothing matched ran no checks at
  all, so every push was accepted. Now every push records a
  `policy/unknown-entries` WARN naming the entries, a non-empty list that
  matches nothing rejects the push ("repository policy enables no checks";
  recorded and relayed in observe mode), the Policy page shows a banner, and
  `nimblegate check` warns and exits non-zero when nothing resolves. An empty
  list still means every frame.
- The empty feed, the SSH keys page, its help and the container hints showed
  push addresses that do not work (`git@<host>:2222/<repo>.git` reads 2222 as
  part of the path). They now show `ssh://git@<host>:2222/~/<repo>.git` for
  the Docker image and the full-path form for bare-metal installs.
- The demo seed enabled frames with the removed `@group` syntax, so the demo
  repos ran no real checks; it now applies kits.

## [0.7.3] - 2026-11-09

### Added

- **`security/no-out-of-tree-references` frame (WARN, Core).** Records a push
  that points outside its own repository: a symlink whose target leaves the
  tree (for example to `/etc/passwd`) and a JS/TS/Svelte/Vue `import` that
  climbs above the repository root. The gate already neutralised such
  symlinks silently; the finding now lands on that push, the feed, Stats and
  the agent API. Severity can be raised per repo; the whitelist and the
  next-push preview apply as for any frame.

### Changed

- `encoding/no-bom` exempts .NET source, project and solution files (`.cs`,
  `.vb`, `.fs`, `.csproj`, `.vbproj`, `.fsproj`, `.sln`), which Visual Studio
  saves with a byte order mark. Other checks still scan them, and a BOM in
  scripts and config files still blocks.

### Fixed

- On a dashboard without `--allow-edits`, the "+ New custom kit" and kit
  Apply buttons are disabled instead of leading to a missing page.

## [0.7.2] - 2026-11-09

### Added

- **Next-push preview on the Policy page.** For the selected repo the page
  states what the gate would do with the latest pushed code under the current
  policy ("the next push would: block X, warn Y") with the list of findings.
  It is the gate's own evaluation: same frames, whitelist, scan settings,
  linters, size cap and timeout. The section loads after the page and the
  dashboard keeps it current in the background.
- **Confirm step for kits and Apply recommended.** Each shows block and warn
  counts now and after applying, marks the findings the change adds, and,
  when an enforcing repo would reject the next push, offers to apply and
  switch to observe mode (never preselected).
- **Whitelist this.** Each blocking finding in a preview can be whitelisted
  for that exact file, with a required reason, in the whitelist the gate
  reads.

### Changed

- The scan banner's per-group "would flag" counts are replaced by the
  preview counts, Core included.
- `.venv`, `venv`, `site-packages`, `__pycache__` and `.svelte-kit` are
  skipped by default, like `node_modules`.
- `golang.org/x/net` v0.62.0.

### Fixed

- **False alarms across the frame set**, found by running every frame over
  about 120,000 real files. What should be caught still is: a corpus of real
  keys, tokens and broken files is caught identically before and after, and
  every frame doc now passes every frame. Among the fixes:
  - Unicode, bidi and non-printable checks skip binary files (images, video,
    archives, PDFs).
  - `no-private-keys-in-repo` needs a key body after the header, so docs and
    detector code that only name the header pass; a public-key `.pem` is not
    a key file.
  - `no-hardcoded-credentials` passes hand-typed AWS placeholder keys.
  - `no-mixed-indent` skips Go raw strings and allows tab-then-space
    alignment in C and Makefiles; `consistent-line-endings` exempts CSV/TSV;
    `no-smart-quotes-in-config` passes JSON that parses.
  - `no-en-dash-in-commands` fires only before a letter, and its suggested
    fix no longer doubles every hyphen.
  - `no-kubeconfig-in-repo`, `no-terraform-state-in-repo`,
    `curl-pipe-shell` (comments) and `migration-script-explicit-env`
    (login/config subcommands, continuation lines).
  - HTML page frames check only whole shipping pages; `dated-todo`,
    `no-pii-in-source`, `markdown-link-check-internal`,
    `no-innerHTML-user-input`, `no-homoglyph-identifiers`,
    `no-unmarked-test-skips` and `cf-pages-headers-baseline` lose their
    common false alarms.
- Whitelist entries are written with a TOML encoder, so unusual paths can no
  longer produce an invalid whitelist file.

## [0.7.1] - 2026-11-08

### Fixed

- **`security/no-plaintext-passwords` no longer blocks docs that name a
  password flag.** A command quoted in backticks and followed by punctuation,
  such as `` `sshpass -p`, `` in a README or changelog, was read as a password
  and blocked the push. Values that are only markup or punctuation, or shorter
  than three characters, are now ignored; real passwords inside backticks
  still block.

## [0.7.0] - 2026-11-08

### Added

- **`security/no-plaintext-passwords` frame (BLOCK).** Blocks plain passwords
  where the surrounding text proves the value is one: a password in a URL
  (`postgres://app:<pw>@db`), a password handed to a command (`mysql -p<pw>`,
  `sshpass -p`, `curl -u user:<pw>`, `PGPASSWORD=`, `docker login -p`,
  `redis-cli -a`), and credential files whose format names the field
  (`.pgpass`, `.netrc`, `.npmrc` tokens, `.pypirc`, `.my.cnf`, Docker
  `config.json` auths, `.vault-token`, Rails `master.key`). This catches
  passwords saved into an agent's approved-command list, such as Claude Code's
  `.claude/settings.local.json`. Placeholders, environment references, local
  hosts and `user:user` dev defaults never fire, and values are never echoed.
  Part of the Core kit (now 19 frames) and every kit built on it.
- **`security/possible-secret` frame (WARN).** Warns about probable secrets
  that cannot be proven: a credential-named field (`dbPassword`, `SECRET_KEY`,
  `apiKey`, `client_secret`) holding a real-looking literal, and a high-entropy
  string next to a secret, token or authorization keyword. Skips tests,
  fixtures, lockfiles, minified files, hashes and UUIDs. Part of the Security
  strict kit only.

### Changed

- The policy page no longer lists empty Framework buckets (Svelte, Astro,
  React, Vue, Go, Python); the Framework section appears once a frame declares
  a framework.

## [0.6.3] - 2026-10-31

### Security

- **Built with Go 1.27.3 and `golang.org/x/net` 0.60.0.** Earlier builds used
  Go 1.27.1, which has known vulnerabilities in code nimblegate calls, including
  HTTP/2 server crash and memory exhaustion bugs, HTTP/1 connection
  desynchronization in `net/http`, and `html/template` and `crypto/tls` fixes.
  Update, especially if the dashboard is reachable by people you don't trust.

### Changed

- Container images use updated Go and Alpine base images, and the release
  workflow uses current versions of its GitHub Actions.

## [0.6.2] - 2026-10-08

### Security

- **The gateway no longer runs linters that execute code from a push.** With
  the `eslint` linter enabled in a repo's gateway policy, a push could include
  its own `node_modules/.bin/eslint`, which the gateway ran during the scan;
  eslint also loads the repo's JavaScript config, and `go-vet` can fetch the
  toolchain a pushed `go.mod` names. Both are now always skipped at the gateway
  (the scan shows why), `gateway doctor` warns about policies that still list
  them, and the dashboard refuses check names that belong to built-in linters.
  A custom linter's command must be on PATH or absolute at the gateway, never a
  path inside the push. Local `nimblegate check` is unchanged. If you enabled
  eslint or go-vet for a gateway repo, update.
- **Git validates pushed objects** (`receive.fsckObjects`) for new repos, so
  malformed trees, such as entries named `.git` or `..`, are refused before the
  scan. `gateway doctor` shows the fix for existing repos.

### Changed

- **Verifiable releases.** Release archives, `checksums.txt` and the container
  image carry signed build-provenance attestations; check a download with
  `gh attestation verify <file> --repo nimblegate/nimblegate` (see SECURITY.md).
- **Container base images** are pinned by digest, the runtime moves to Alpine
  3.24 (3.20 is out of support), and the s6-overlay downloads are checked
  against their published SHA-256.
- **SECURITY.md** describes what the gateway stores, what it discards and
  every outbound connection; the GitHub ZIP download extracts without errors.

## [0.6.1] - 2026-10-04

### Added

- **Doctor shows how to compare with the upstream.** Each repo's connect steps
  (`gateway doctor` and Health -> Diagnostics) end with the command that prints
  the upstream's HEAD, run on the gateway, so its SHA can be compared with the
  gateway's. Bare metal runs it as the git user; credentials in the upstream URL
  are never printed.

### Changed

- **Docs moved to [nimblegate.com/docs](https://nimblegate.com/docs/).** The
  guides now live on the site, with short quick-start guides, an FAQ and a
  page for every frame. The dashboard's help panels, CLI hints, the cloud-init
  banner and the bare-metal deploy files link there. The old `docs/*.md` paths
  stay as short pointers, so older links keep working.
- **Readable titles for 19 frames** whose title was just their ID, for example
  "Commits must not skip hooks with --no-verify".
- **README** is shorter, with a how-it-works diagram that has a vertical
  version for phones.

## [0.6.0] - 2026-09-28

### Added

- **Agent shortcuts: six frames and a kit.** They flag the ways a build is
  made to look green without being fixed: skipped or focused tests
  (`no-unmarked-test-skips`), tests that cannot fail (`no-placeholder-tests`),
  production code that detects test runs (`no-test-special-casing`), a test
  command that runs nothing (`no-noop-test-script`), CI told to ignore
  failures (`no-weakened-ci`) and linters switched off for a whole file
  (`no-blanket-lint-disable`). All are WARN, in the `app-correctness`
  category. The new `agent-shortcuts` kit applies all six in one click and
  stacks on any project kit. They are in no other kit, so a repo with its own
  frame list gets them only when enabled; a repo whose `enabled` list is empty
  runs every frame and sees them after upgrading. An intended case is exempted
  with a whitelist entry or an `appframes:disable-next-line` marker.

### Fixed

- **No more false warnings on Hugo and Jekyll sites.** The page checks
  (required meta, SEO meta, markup validity) judged every template partial as
  a whole page, so a static site warned on each push. Files under Hugo's
  `layouts/` or Jekyll's `_layouts/` and `_includes/`, next to the
  generator's config, are now skipped; the built pages are still checked. The
  placeholder check no longer counts README, CHANGELOG and similar repository
  docs as shipping content, and the internal link check treats `/...` links in
  a Hugo site's `content/` as site addresses.
- **The Policy page shows the Encoding strict quick-start button.** The docs
  and help always listed it beside Security strict, but the page never
  rendered it.
- **The agent API checks the repo name before reading policy.** A `repo`
  parameter such as `../..` made the observe-mode lookup read a
  `gateway.toml` outside the policy root (it needed the API token and
  revealed only one yes/no value). The name is now validated like the rest of
  the API. Repo-name checks elsewhere were restructured so code scanning can
  follow them, and setting the receive cap runs git inside the bare repo
  instead of passing its path as an argument.
- **Upstream URLs are validated and trimmed.** Adding or editing a repo
  rejects option-shaped (`-...`) and `<helper>::` URLs, trims whitespace and
  control characters, and spots the same upstream written differently (a path
  and its `file://` form, a trailing slash or `.git`, SSH and HTTPS forms of
  one remote). The seed fetch runs with a restricted set of git transports.

## [0.5.0] - 2026-09-25

### Added

- **Overlaps: see when open branches change the same files.** When parallel
  agents push to one repo, an accepted push in enforce mode is compared with
  the other open branches, and any files they both change are recorded. The
  feed marks those pushes, a new Overlaps page lists current and recorded
  overlaps, and an opt-in `push.overlap` webhook event tells the orchestrator
  immediately. Advisory only: nothing is blocked and the pusher sees nothing.
- **Commit SHAs open the commit on your git host.** Short SHAs on the Feed
  and Overlaps pages link to the upstream's commit page. `https://` upstreams
  and SSH upstreams on the big public hosts work without setup; a self-hosted
  host reached over SSH gets one line under Settings → Commit links mapping it
  to its web address. Where no link can be worked out, clicking copies the SHA.

### Changed

- **Each GitHub release shows its changelog section.** The release notes are
  now the version's `CHANGELOG.md` section instead of a list of commit IDs, and
  a tag with no section fails before anything is published. The container
  image now publishes only after the binaries and the release page succeed.

### Fixed

- **Saving the Notification rail no longer drops policy settings.** The save
  rewrote `gateway.toml` with only five known keys, so `gate-all-refs`,
  `delete-protected-refs` and `max-input-size` were silently removed - on a
  repo using `gate-all-refs`, saving the form turned its catch-all gating off.
  Every other key is now kept, and the file is written 0640 instead of
  world-readable, since it can hold the webhook secret.
- **The help panel shows real help on every page.** The Auto-PR setup page
  showed "Help for this page hasn't been written yet"; it now shows the
  Auto-PR help. That fallback is no longer cached, so it cannot linger after an
  upgrade, and a help load that fails (for example during a restart) now says
  so and retries on the next open instead of leaving the panel empty.
- **The top-of-page import check only reads files inside the pushed tree.**
  It resolved `import` paths from the scanned files without keeping them
  inside the tree, so a pushed import such as `../../../some/file` made the
  gate open that file on the gateway host. Imports that climb out of the tree
  are now treated as unresolvable, as symlinks pointing outside already were.
- **Health shows a whitelist that will not load.** Such a whitelist makes the
  gate reject every push to the repo while the pusher sees only "rejected".
  Health now names the repo, the reason and the file to fix, and `gateway
  doctor` reports how many entries a working whitelist has.
- **Stats shows the whitelist as a count, not a second copy.** Each repo's
  header line now reads "whitelist: N entries" with a link to Policy →
  Whitelist, where the entries are listed and edited; the full table at the
  bottom of Stats was buried under long recurring-findings lists.
- **The feed no longer jumps to the bottom on refresh.** Opening a finding
  pill, a branch or a commit link left it focused, and the next auto-refresh
  replaced that element, which made the browser scroll to the end of the page.
  The feed now keeps your scroll position, and the opened pill keeps focus.
- **Rows from "Load older" behave like the rest of the feed.** Their finding
  pills and branches now open on click, the status chips and search box filter
  them, day separators continue into them, and their columns line up with the
  rows above.

- **Long branch names and timestamps stay inside their feed columns.** Branch
  names such as `agent/claude/checkout-tax` now wrap after a slash instead of
  running under the status pills, and a timestamp that does not fit wraps
  between date and time instead of overlapping the repo name.
- **A local-path upstream was reported as broken.** An absolute path or
  `file://` upstream relays with a plain `git push` and needs no credential,
  but doctor failed it as an unsupported scheme and warned the relay would
  fail without a credential, the setup check raised a blocking missing
  credential, and the Repos page showed "credential unset". Doctor now checks
  that a repository exists at the path, and the credential checks treat it
  like SSH. It also warns when an account that relays there cannot use the
  repository because another user owns it, and gives the `safe.directory`
  command that fixes it.

- **Doctor blamed the credential when the upstream refused a push as
  non-fast-forward.** That rejection means the upstream holds commits the
  gateway does not, from a direct push or rewritten history, and the credential
  worked. Doctor now says so and prints the commands to compare the two sides
  and resolve it either way. Git's working-copy hints no longer appear on
  doctor or Health, and the Repos badge points to doctor instead of the URL
  and credential.

## [0.4.7] - 2026-09-12

### Changed

- **Building from source now needs Go 1.27.** Go 1.25 is out of security
  support. `go.mod` requires 1.27 and names go1.27.1 as its toolchain, so
  `go build` fetches a patched compiler when the local one is older. The
  release images and binaries are built with 1.27.

### Fixed

- **Messages and help still quoted the old `0600` file mode.** The `gateway add`
  hint, the dashboard's credential forms and the Repos help page told operators
  the credential and `gateway.toml` are stored `0600`. They have been written
  `0640` since 0.4.6, and a credential created by hand at `0600` on a bare-metal
  install is unreadable to the relay user. The text now says `0640`.

- **Doctor and the Repos page kept flagging a relay failure the backstop had
  already repaired.** A push whose relay failed stayed marked as failed until
  the next push, even after the relay service had confirmed the upstream
  matched. A failed branch push now counts as recovered once a later backstop
  pass succeeds. Failed tag pushes and deletions, which the backstop never
  re-sends, still show as failed, as do failures recorded before this version.

### Security

- **Updated `golang.org/x/crypto` to v0.57.0 and `golang.org/x/net` to v0.59.0.**
  This clears three x/crypto SSH advisories and an x/net DNS-parser panic that
  scanners flagged. nimblegate calls none of the affected functions: it only
  parses and fingerprints SSH keys.

## [0.4.6] - 2026-09-11

### Added

- **`gateway doctor` checks the relay user's file access.** The
  privilege-separated relay runs as its own account, and the whole boundary is
  file permissions between it and the dashboard - the one thing nothing
  verified. A per-repo **Relay access** check now asks what that user would
  ask: can it read `gateway.toml` and `credential`, can it write the policy dir
  where `relay-status.json` goes. A failure names the file and prints the exact
  `chmod`. The account is resolved rather than assumed: where a repo routes its
  pushes through the relay socket, the socket's owner is the account that
  created it; where the hooks carry no socket and pushes relay inline, the
  reconcile backstop still runs as its own user, read from that unit's `User=`.
  A shape with neither - the container image - emits nothing, since one account
  owns both sides there.

### Fixed

- **`gateway add` and the credential store now validate the repo name.** Both
  joined the caller's name straight into a path. Every other store method guards
  with `safeRepoName`; these two trusted their callers, and while the dashboard
  validates before either is reached, `gateway add --name ../..` from the CLI
  wrote outside the roots. Both now reject anything that is not a single path
  segment. (Found by CodeQL's `go/path-injection` on the policy writer, which
  re-flagged unchanged code because the mode literal on its line moved.)

- **The privilege-separated relay could not read the files it needs.**
  `gateway.toml`, `credential` and `relay-status.json` are each written by one
  account and read by the other, and all three were written owner-only, which
  no group membership can rescue. On an affected gateway the relay failed
  `load policy: permission denied` for every repo and delivered nothing, while
  the gate kept accepting pushes - and `SECURITY-MODEL.md` had required
  `gateway.toml` to be relay-readable at `0640` all along. All three writers now
  use `0640` (world read still off) with an explicit `Chmod`, since a create
  mode is umask-masked and an existing file keeps its own; `gateway add` also
  makes each repo's policy dir setgid and group-writable so the relay can write
  its status file and the dashboard can still read it back. **Updating the
  binary does not repair files already on disk** - run `gateway doctor` after
  updating and apply what **Relay access** reports. The security model now
  names `nbg-relay:0600` on `credential` as the hardened setting rather than
  the default, because at `0640` in the shared group the `git` user can read
  the token.

- **Doctor printed a push URL that only works on the container.** The connect
  block built `ssh://git@<host>:<port>/~/<repo>.git`, which resolves only where
  the git user's home is the activation root - true in the image, which
  symlinks it there, false on a bare-metal install that leaves the home at
  `/home/git`. Bare-metal operators were handed a `git remote set-url` that
  could not work, and a `git ls-remote` to confirm it that failed the same way.
  It now prints the repo's full path under the repos root, which routes under
  plain git-shell, under the scoped forced command, and in the image. The path
  is the activation link rather than the resolved directory, so deactivating a
  repo still retires the URL.

- **The dashboard logo and nav icons blew up when the stylesheet was missing.**
  The inline SVGs carried only a `viewBox`, so a page delivered without its
  styles, such as a tab restored while the dashboard was still starting,
  rendered the login logo and every rail icon at the browser's 300x150
  default. Each now declares its own width and height; the stylesheet still
  sets the final size.

## [0.4.5] - 2026-09-03

### Fixed

- **Linter findings no longer link to a dead page.** The gateway's frames page
  built an empty project config, so a synthetic linter ID (`app-correctness/
  <name>`) never resolved and the stats page's own frame links 404'd on it. The
  page now loads the selected repo's policy and renders a linter detail view,
  matching what the local dashboard has always done. Both stats tables carry the
  repo in the link, since a linter ID only means something against the policy
  that declares it. An ID whose linter the policy has since dropped now explains
  itself - its findings stay in the feed and the stats tables forever, so the
  page says why there is nothing left to describe rather than reading like a
  broken link.

## [0.4.4] - 2026-09-03

Superseded by 0.4.5, which is identical plus a corrected pin. The published
0.4.4 image was built from a commit whose `compose.yaml` still pinned `0.4.3`,
so `docker compose up -d` at that tag starts the previous image.

## [0.4.3] - 2026-09-03

### Added

- **The feed shows what the whitelist exempted.** Suppressions were already
  recorded on every push so a bypass could never be silent, but nothing read
  them back: a fully whitelisted frame was demoted to PASS and a partial
  suppression rebuilt its reason from the surviving hits alone, so the feed
  looked identical to a push that found nothing. Rows now carry an `N
  suppressed` pill, collapsed behind a count and drawn outside the BLOCK/WARN
  geometry because it did not affect the decision. The record gained the
  severity the frame would have reported, so an exemption says whether it
  would have blocked.

- **Findings say whether they came from a linter.** Configured linters are
  namespaced under `app-correctness/`, which is also a real stdlib category,
  so `app-correctness/todo-markers` and `app-correctness/dynamic-env-declared`
  were indistinguishable - and a linter has no catalog entry and stops
  existing when the config drops it, which is what makes a stale whitelist
  entry naming one reject every push. The origin is stamped when the push is
  judged rather than inferred from current config, so old rows stay accurate
  after a linter is removed.

- **`gateway doctor` now checks that each repo's whitelist loads.** The gate
  reads it before any frame runs and refuses the push when it cannot parse or
  validate it, reporting only a bare `refs/heads/main: rejected` because the
  cause names gateway internals. An entry naming a frame or linter that has
  since been removed therefore failed every push with no visible reason, and
  the detail was only in the operator-side events file. Doctor reports it as a
  per-repo FAIL naming the offending entry.

- **`encoding/no-en-dash-in-commands` now reads commands in markdown.** It was
  scoped to shell files and workflow YAML, so `curl -X` written with an en dash
  inside a README fence sailed through - the highest-impact instance of the
  paste bug it exists for, since readers copy from READMEs. Markdown is scanned
  for code regions only: fenced blocks (``` and ~~~, tagged or not) and inline
  code spans. Prose is untouched, because a letter-adjacent en dash is correct
  there ("the Berlin-Paris route"). Indented 4-space blocks are deliberately
  not recognised. **This blocks pushes it previously allowed**, so a README
  carrying a stylistic en dash inside a code span will need fixing or
  suppressing on upgrade.

- **Every stdlib frame is now graded against a test corpus.** The selection
  runner existed and nothing ran it across the catalog - `gateway doctor`
  graded a single frame as a sanity check - so a frame could stop catching what
  its own corpus describes with no test noticing. All 51 frames now ship
  positives and negatives and are graded on every run; a frame added without a
  corpus fails the build.
- **A suppression marker naming a frame that does not exist is now reported.**
  `appframes:disable` markers were never validated, so a marker for a renamed
  or misspelled frame silenced nothing and said nothing. `nimblegate check`
  warns through the same channel as frames that fail to load, validated against
  every frame that exists rather than the enabled set, so suppressing a frame
  this repo has switched off stays quiet.

- **`security/no-hardcoded-credentials` now catches AWS secret access keys.**
  Only the access key ID (`AKIA…`) was matched, so a config committing just
  `AWS_SECRET_ACCESS_KEY=…` passed the gate - found by pushing one at a test
  gateway. The value is 40 characters of `[A-Za-z0-9/+=]`, the same shape as
  every git SHA and base64 blob, so it is matched only in an assignment that
  names it; a bare 40-char token is still ignored, because catching it would
  fire on every lockfile. AWS's two published example secrets join the
  documentation sentinels already excluded for the key IDs.
- **AI provider keys are now stdlib, not an opt-in linter.** An agent leaking
  the key to its own model provider is the scenario this tool is built around,
  and a default install caught a leaked Stripe key while letting an Anthropic
  or OpenAI one through - `sk-…` existed only as a starter linter an operator
  had to add by hand. `security/no-hardcoded-credentials` now blocks Anthropic
  (`sk-ant-…`), OpenAI (`sk-…`, `sk-proj-…`, `sk-svcacct-…`, `sk-admin-…`),
  Hugging Face (`hf_…`), Groq (`gsk_…`) and xAI (`xai-…`). Providers issuing
  bare fixed-length alphanumerics (Mistral, Cohere) stay out: there is no
  prefix to anchor on, so a pattern would fire on every hash.
- **Credential patterns now match a token embedded in surrounding text.** Every
  pattern carried `\b` anchors, and a word boundary needs a word/non-word
  transition - so a token glued to a letter, digit or underscore was invisible.
  `test_ghp_…`, `ghp_…_dev` and `ghp_…X` all passed the gate while the same
  token in quotes was blocked, which made one padding character a way around a
  credential gate. The anchors are gone; a token is now found wherever it
  literally appears, including inside minified JavaScript, a CSV cell, a SQL
  insert or a 4000-character line. A token split across string concatenation or
  stored base64-encoded remains out of reach of any matcher, and is now
  documented as such.

### Fixed

- **A disable marker inside a string literal no longer switches a frame off.**
  All 44 checks skipped a file when `appframes:disable <id>` appeared anywhere
  in its body, with no requirement that it be a comment. Every check declares
  its own marker as a string const, so each was exempt from itself on its own
  source file, and a marker quoted in a fixture exempted that fixture's whole
  file - which hid eight AI-provider keys from the gate for a release cycle.
  A marker now counts only when it holds its line behind whitespace and an
  optional comment opener. Seven files that were being skipped by accident now
  carry a deliberate marker instead.

- **Three frames blocked legitimate Unicode.** A subdivision flag emoji is
  `U+1F3F4` plus tag letters terminated by `U+E007F`, so
  `security/no-invisible-tag-chars` rejected a README naming Scotland or Wales
  at BLOCK severity. An emoji ZWJ sequence joins two emoji with `U+200D`, so
  `security/no-zero-width-in-source` rejected any UI string carrying one, and
  `encoding/no-zero-width-in-content` warned on the same in prose. Only
  well-formed sequences are skipped: an unterminated tag run, a cancel tag with
  nothing before it, and a joiner touching a letter on either side all still
  fire - that last one being the identifier forgery the frame exists for.
- **42 suppression examples across 26 frame documents named a stale category**,
  so a reader copying the example from the docs got a marker that silenced
  nothing (`convention/dated-todo` for a frame declaring
  `category: documentation`, `convention/html-img-alt`, and 40 more).

- **The Auto-PR page's delivery counter could never report a success.** It read
  `audit.log` raw, and nothing writes a delivery outcome back into a record -
  the log is append-only, so those fields are populated only by
  `CorrelateNotificationStatus` at read time. A gateway with a sticky comment
  demonstrably posted on a live PR showed `0 / 5`. It now correlates before
  counting, and the column is named **24h settled**: a record that has left the
  queue without being deadlettered. That is the honest ceiling, because a
  rejection on a ref with no open PR skips the comment step by design and
  settles exactly like one that commented. The Activity tab's rows say
  `settled` for the same reason - it previously said `delivered` for
  notifications that were never sent.

## [0.4.2] - 2026-09-01

### Fixed

- **"Apply recommended" could turn gating off.** The scan recommendation passed
  kit names into `[frames] enabled`, which holds frame IDs. A kit name matches
  no frame, and a non-empty allowlist replaces the empty-means-every-frame
  default - so a repo whose list held only kit names ran no checks at all,
  while the dashboard and `gateway doctor` both reported those entries as
  active frames. Kits are now expanded to their frame IDs and recorded under
  `[ui] applied_kits`, the same way the Apply-kit button already did.
- **Existing repos are repaired on startup.** A warning alone would leave
  affected repos ungated, so the dashboard rewrites kit names in
  `[frames] enabled` into frame IDs before it starts serving. Empty lists stay
  empty, clean repos are untouched, and unrecognised entries are kept rather
  than silently dropped.
- **`gateway doctor` misread the frame allowlist.** An empty list means every
  stdlib frame runs; doctor reported it as a failure. It now reports OK for an
  empty list, WARN when some entries resolve to no frame, and FAIL only when
  none resolve and nothing is actually being checked.
- **Turning a frame on from the tuning page accepted any string.** `toggleFrame`
  now rejects an id that names no stdlib frame, closing the other route into
  the allowlist.
- **Doctor printed a push port it could not know.** The SSH-gate line reported
  the port the probe reached with "push to this port from your dev box" -
  inside the container that is sshd's internal `22`, not the published `2222`
  the operator uses - while the connect URLs hardcoded `2222`, which is wrong
  on bare metal, where sshd is on `22`. On a real gateway the two lines
  contradicted each other in one report. Each deploy path now declares its
  published port through `NIMBLEGATE_PUBLIC_SSH_PORT` (`compose.yaml` from the
  same variable it publishes, the bare-metal dashboard unit as `22`), and
  doctor resolves that first, then the port the probe reached where that
  observation means anything, then the install shape's own convention - 22 on
  bare metal, 2222 for the compose publish. A container's probe is deliberately
  ignored: it reaches sshd inside the container, never the published port.
  `gateway doctor --push-port` overrides. The reachability probe now tries the
  declared port before the `2222, 22` conventions, so a gateway whose sshd was
  moved is no longer reported unreachable - or, on a host with something else
  bound to 2222, reported reachable at the wrong service.
- **The container dashboard could not see the container's environment.** Its s6
  run script used a plain `#!/bin/sh`, which gets s6's environment rather than
  the container's; it is now `#!/command/with-contenv sh`.
- **The Relay check ignored the only signal a container has.** It read
  `relay-status.json`, written solely by the reconcile backstop in
  `gateway relay-service`, so a gateway relaying every push reported "no relay
  status yet" forever when that service was not running - and the published
  image runs no such service at all, relaying inline from post-receive. It now
  reads the per-push `relay-ok` / `relay-failed` events the dashboard's
  **Repos** page already used, and the two agree. A push that never reached the
  upstream is a failure even when a backstop record says otherwise.
- **Doctor printed remediation for the install it was not running on.** The
  bind-host fix named compose variables to bare-metal operators, and the relay
  advice named `systemctl` inside a container that has no such service. The
  facts a gateway cannot observe about itself now live in one `InstallProfile`
  per shape, declared by the image (`NIMBLEGATE_INSTALL=container`) and by the
  bare-metal unit, with `/run/s6` and `/run/systemd/system` as fallback
  detection. The report names the shape it resolved. Drift recovery is reported
  once, as a `Relay retry` check, only by shapes that have one, phrased for a
  first-time reader - it says pushes relay as normal before it says what is
  missing - and reported as an absence of retries rather than a stopped service
  (a backstop that runs but cannot read its policy files leaves no record
  either), with no command attached - starting that service needs the relay user provisioned
  first, so a one-liner would be advice that silently does nothing.
- **The reconcile backstop skipped repos in silence.** `ReconcileAll` passed
  over any repo it could not resolve with a bare `continue`, and discarded the
  error from writing the status record. A relay user that cannot read a
  git-owned `0600` policy file therefore skipped every repo, wrote nothing, and
  logged nothing - a service that reconciles no repo at all was
  indistinguishable from one with nothing to do. Skips and failed status writes
  now travel back in `ReconcileResult` and are logged once per repo, with the
  status-write message naming the consequence: the dashboard and doctor will
  report the backstop as never run.
- **The connect steps assumed you were reading them in the dashboard.** Step 3
  said "the value shown is the address you reached this dashboard on" in CLI
  output, where no dashboard was involved.

## [0.4.1] - 2026-08-28

### Fixed

- **`nimblegate uninstall` could delete part of your shell rc file.** The
  uninstall path scanned the rc file, dropped the wrapper block, and wrote the
  rest back - but discarded the scanner's error. `bufio.Scanner` stops at any
  line over 64 KB, so a single long line (a large exported variable, a minified
  completion script) made it write back only the lines above that point,
  silently deleting everything below. It now refuses and leaves the file
  untouched, so the wrapper stays installed rather than the config being lost.
- **The Settings About tab hid license read errors.** `LoadLicense` returns a
  zero value and no error when the file is simply absent, so a non-nil error
  always means a real fault - bad permissions, malformed TOML. It was
  discarded, rendering the install as unlicensed with no signal. The tab now
  shows a warning callout with the cause.
- The demo snapshot's inline-script strip missed `<SCRIPT>`, mixed case, and
  close tags carrying attributes (`</script foo="bar">`). Build-time transform
  over first-party output, so not a trust boundary, but the loose form is free.

### Changed

- **The notification rail's two toggles default on.** *Enable notifications for
  this repo* and *Also send notifications in observe mode* now render checked
  for a repo with no `[notification]` section, so saving the rail once turns the
  auto-PR loop on. Observe mode is the recommended way to onboard a repo, and
  notifications off there means evaluating the gateway with the loop invisible.
  Form prefill only: an unsaved repo keeps the section absent and the rail
  inactive. "Reset section to defaults" resets to enabled to match.
- Releases now publish when the tag is pushed instead of waiting as a draft
  (`.goreleaser.yaml` `draft: false`).

### Documentation

- The policy help page names all six per-tier hour defaults instead of stopping
  at three.

## [0.4.0] - 2026-08-27

### Security

- **`gateway add --name ../evil` wrote outside the configured roots.** The
  dashboard has validated repo names since v0.1.0; no CLI path did. A name
  containing `..` or a separator became part of the policy and bare-repo paths,
  so registration landed outside `--policy-root`. `add`, `archive`, `delete`,
  `restore` and `rescan` now run the same predicate the dashboard uses, before
  any path is built. `delete --name ../x --yes` was the sharpest case.

### Changed

- **The gateway path flags default to the layout that ships.** Every `gateway`
  subcommand defaulted `--policy-root` to `/etc/nimblegate-gateway/repos` and
  `--repos-root` to `/srv/nimblegate-gateway/repos`, paths nothing installs to.
  Both the container and the systemd units use `/srv/gateway/cfg` and
  `/srv/gateway/repos`, which are now the defaults. Run any gateway command
  without path flags and it reads the gateway's real data. If you hand-installed
  elsewhere, keep passing the flags you already pass.
- **`gateway doctor` no longer reports an empty frame allowlist as a failure.**
  An empty `[frames] enabled` runs *every* stdlib frame - the list is an
  allowlist consulted only when non-empty. Doctor called that "no frames/rules
  active; pushes relay unchecked", and its implied remedy (apply a kit) is the
  one action that reduces coverage. Both states now say which mode a repo is in.
- **`gateway dashboard --repos-root` defaults**, so live check preview and the
  staging-health section on `/health` work without the flag.

### Added

- **`gateway add --kit`** applies a starter kit at registration, matching what
  the dashboard's Add form does. Opt-in: leave it off and the allowlist stays
  empty, which runs every stdlib frame. Unknown kit names are rejected before
  the repo is created.
- The seeded `appframes.toml` carries a comment explaining that an empty
  `enabled` list means every frame, and that adding entries narrows the set.

### Fixed

- `gateway restore` on an unknown repo reported a raw `stat ...: no such file
  or directory`; it now says no such repo is archived, and a genuine I/O error
  still surfaces as itself.
- `gateway rescan` on an unregistered repo said "no commits to scan"; it now
  says the repo is not registered. The first-push scan's "no ref to archive"
  wording collided with the `gateway archive` command and is now "no commits
  to scan".
- `gateway doctor`'s authorized-keys hint pointed at `/ssh-keys`, which reads
  as a filesystem path in CLI output; it now names the dashboard page.

### Documentation

- The command-line reference no longer instructs operators to pass
  `--policy-root` and `--repos-root` on every invocation.
- `frames.md`, `policy-authoring.md` and the server guide state that an empty
  frame allowlist runs every stdlib frame. The server guide's "minimal policy"
  example silently took a repo from 51 frames to 3.
- Every kit frame count in `frames.md` was stale (core 15 to 18, web-app 27 to
  30, cf-pages 29 to 32, cf-workers 20 to 23, security-strict 10 to 14); the
  table is now pinned to `stdlib.toml` by a test.
- Four internal working documents (`v0.5-candidates`, `test-suite-findings`,
  `auto-pr-implementation-notes`, `positioning`) are no longer published.

## [0.3.3] - 2026-08-27

### Security

- **A pushed symlink could make the gate read files outside the repo.** Frames
  read whatever the staged tree contains, and a tree is attacker-controlled: a
  committed `cred -> /etc/nimblegate-gateway/repos/<name>/credential` had the
  gate open that file and report findings about it - an arbitrary-read oracle
  over anything the gateway user can read, including other repos and the
  gateway's own upstream credential. Staging now replaces every symlink whose
  target resolves outside the staged tree with an empty regular file, before
  any frame runs. Links that stay inside the tree are ordinary content and are
  still scanned. Writing outside the tree was never possible: a git tree holds
  no `..` entry and cannot carry both a symlink `x` and an entry under `x/`.
- **Scan failures no longer leaked gateway internals to the pusher.** A push the
  gate could not evaluate printed its cause verbatim, so a client able to fill
  the disk received `ERROR [gateway] materialize: untar: exit status 2` -
  revealing the gateway and its extraction mechanism. The reject is now the
  neutral per-ref line any host prints; the cause goes to the audit log.
- **Connection timeouts on both dashboards.** They listened via the zero-value
  `http.Server`, so a client dribbling headers held a handler goroutine
  indefinitely. Header, read, write, and idle deadlines are now set.

### Added

- **`[gateway]` section in `<policy-root>/gateway.toml`**: `scan_tmpdir` moves
  where pushed trees are staged (default `<repos-root>/_scan-tmp`, deliberately
  not `/tmp`, which is tmpfs on most distributions - staging a full copy of
  every in-flight push there is how a large repo becomes an out-of-memory kill);
  `max_tree_bytes` caps what one push may expand to (default 2 GiB, 0 =
  unlimited) - `max-input-size` bounds the compressed pack and says nothing
  about the tree, since a blob of zeros extracts in full; `scan_timeout` bounds
  one push's frame run (default 5m, 0 = no deadline).
- **`/health` reports memory pressure** from the kernel's PSI counters (the
  container's own figure under a memory limit, the host's otherwise), warning
  before the OOM killer intervenes rather than after. Also reports the effective
  scan-staging directory with free space on *its* filesystem, and counts pushes
  that could not be scanned in the last 24h.
- **Misplaced `[gateway]` keys are reported** on `/health` and by
  `gateway doctor`. A knob written without a `[gateway]` header, under another
  section, or into `<policy-root>/<repo>/gateway.toml` - the per-repo policy
  file that shares its filename - parses cleanly and does nothing.

### Fixed

- **A gate that cannot evaluate a push now says so distinctly.** Scan failures
  carry `gateway/scan-failed` rather than collapsing into a frame finding: still
  a reject under enforcement, but the notification rail and a `scan-failed`
  event fire even under observe, where the push is relayed unscanned and nothing
  else would tell the operator that scanning had stopped.
- **Extraction failures name their cause.** `tar`'s stderr was discarded, so a
  full filesystem reported only `exit status 2`; the audit record now carries
  `No space left on device`.
- Upstream API responses and agent-API request bodies are read under a cap
  rather than buffered whole.

## [0.3.2] - 2026-08-22

### Fixed

- **Nested branch names were never gated.** Protected-ref patterns matched with
  `path.Match`, whose `*` does not cross `/`, so the default `refs/heads/*`
  checked `main` and `hotfix-1` but silently skipped `agent/task-1`,
  `feature/login`, `fix/bug` and `dependabot/...` - the naming coding agents
  actually use. Those pushes relayed to the upstream unchecked, wrote no audit
  row and no finding, and returned success, so there was nothing to notice; the
  auto-PR loop could never fire on them because it triggers on a rejected push.
  A trailing `/*` is now recursive and matches at any depth, so existing
  configs become correct without being edited. Ref-pattern validation uses the
  same matcher, so a pattern that loads cannot then fail to gate.

  **On upgrade, branches that previously passed will start being checked.** They
  were not passing because they were clean - they were never inspected. Expect
  findings on feature branches that pushed cleanly before.

- `gateway doctor` reports FAIL when a repo's protected-ref patterns cannot
  match nested branch names, naming the gap and the fix. An ungated push leaves
  no trace, so this is the only place the gap is discoverable.

## [0.3.1] - 2026-08-22

### Fixed

- Dashboard on narrow screens: the feed's decision timestamp no longer paints
  over the repo name, wide tables (repos, health, reports) scroll inside their
  own section instead of dragging the whole page sideways, and long upstream
  URLs wrap rather than forcing the repos table wider than the viewport. The
  narrow-screen feed layout now engages at 760px, the same width at which the
  nav rail collapses, instead of 600px.

## [0.3.0] - 2026-08-21

### Added

- **Six new built-in frames, 45 -> 51.** A files-that-never-belong-in-history
  pack, plus `commands/approved-registries-only` (flags Maven/Gradle, npm and
  pip dependency sources that bypass your approved registry mirror) and a PII
  frame that catches checksum-validated personal data in source and fixtures.
- **One-file VPS deploy.** `deploy/cloud-init.yaml` is pasted into the user-data
  field at server creation and boots the box with Docker, the gateway running, a
  firewall allowing only 22 and 2222 inbound, key-only SSH, and the setup token
  on the login banner. Documents the embedded-key options
  (`ssh_authorized_keys` / `ssh_import_id`) and warns that a server created
  without a key at creation time cannot be logged into.
- **`docs/connecting.md`**, a cross-platform guide for pointing a machine and
  its agents at the gateway (Windows/macOS/Linux, the agent workflow, running
  several agents, and a troubleshooting table).
- **Monthly commercial plan** at $10/month alongside the existing $99/year, and
  a licensing FAQ in `COMMERCIAL.md` covering the common free-vs-commercial
  cases.
- **Operations guidance** for credential lifecycle (rotation cadence table) and
  a compromise-recovery runbook, plus an optional outbound-allowlist hardening
  section.

### Changed

- The frames catalog hides browse axes with zero frames, so empty Platform and
  Framework columns no longer appear.
- The dashboard whitelist accepts custom linter IDs and surfaces load errors
  instead of rendering an empty panel.
- `security/no-hardcoded-credentials` no longer flags the documentation
  sentinels published in AWS examples.
- Registry frame docs and examples no longer name specific vendors.

### Fixed

- `gateway token` reports an actionable error when the auth database cannot be
  opened, instead of failing opaquely on first run.
- Install docs: the dashboard tunnel now uses the IPv4 `127.0.0.1` form (the
  `localhost` form silently connects to nothing over IPv6), the protected-refs
  default is stated correctly as `refs/heads/*`, the air-gapped build tag is
  matched to the tag `compose.yaml` pins, and the bare-metal push URL uses the
  absolute repos path rather than the `~/` shorthand.
- README no longer implies the gateway opens pull requests; it comments on
  existing ones.

### Security

- Bumped `golang.org/x/net` 0.54.0 -> 0.55.0, fixing an HTML-parser
  denial-of-service reachable through the HTML frames.

## [0.2.0] - 2026-06-30

### Added

- **Relay health surfacing.** The reconcile backstop now records each repo's
  relay outcome (last attempt/success, ok, redacted error, refs re-pushed) and
  the relay-service logs failures on state transition and reconciles once at
  startup, so a relay that silently stopped delivering (accepted pushes the
  upstream never received) is now visible: a Relay column on the Health page, a
  "relay failing" badge on the repo row, and a Relay check in `gateway doctor`.
  All read persisted status with no extra network calls.
- **`gateway doctor` preflight diagnostics.** A read-only command (and a new
  Diagnostics sub-tab on the Health page) that reports first-run and connect
  problems as OK/WARN/FAIL with fix hints: version/stale-binary, dashboard bind
  host + remote-tunnel hint, SSH gate reachability (probes both the container
  2222 and bare-metal 22 ports), authorized keys (listed by fingerprint + label,
  read from the dashboard's configured path), and per repo the bare-repo path +
  exact push URL, HTTPS upstream, credential, gated refs, active frames,
  notification state, and (live) upstream auth. Detects the bare-metal keys-path
  split (keys at sshd's `/home/git/.ssh/authorized_keys` while the dashboard
  manages a different file) and emits the bridge fix. Includes a copy-paste block
  to connect a dev box or agent. The CLI exits non-zero on any FAIL; the
  dashboard tab runs live connectivity checks only on request.
- **Commercial-license self-attestation.** A status pill in the dashboard top
  bar reads "Non-commercial use" by default and flips to "Licensed" once you
  record a license on Settings -> About (checkbox + optional Lemon Squeezy order
  reference). Honor-system only: it is stored locally in `license.toml`, is never
  validated, and contacts no server. A "Get a license" link points to the
  commercial-license purchase path.

### Changed

- New repos now default their protected refs to `refs/heads/*` (gate every
  branch) instead of `refs/heads/main`, so the auto-PR fix-loop works on agent
  feature branches out of the box. Content-gating only; branch deletion stays
  protected on `main`/`master`, so feature branches remain deletable. Existing
  repos keep their stored setting.

### Security

- Reject unsafe repo names before any path is constructed across the policy and
  access stores (defense-in-depth path-confinement; repo names are already
  validated at every HTTP entry).
- Validate upstream URLs and add the `--` option terminator to git invocations
  in seeding and reconciliation, preventing a hostile URL from being read as a
  git option. The upstream URL never appears in argv where it could be misread.
- HTML-escape reflected dashboard output (frame id, severity, repo name).
- Restrict the post-login redirect to same-site local paths (reject `//` and
  `/\` forms; host-checked).
- Bounds-check the audit retention integer conversion.
- Document in `SECURITY.md` that test fixtures and rule definitions intentionally
  contain detection patterns, which produce expected scanner false positives.

### Fixed

- Handle close/flush errors when writing the audit log, event log, and
  notification queue, so a failed flush can no longer silently lose a record.
- Make active fix-loop selection deterministic on ties (sort by PR number).
- Close files in the demo static-build script; remove dead code in several
  frame checks.

## [0.1.0] - 2026-06-25

Initial public release. nimblegate is a self-hosted git push gateway that checks
an AI agent's pushes against your rules **before** they reach your real repo, and
relays the clean ones through byte-for-byte unchanged.

### The gate

- Pre-receive policy engine: pushes to protected refs are checked against the
  enabled frames (rules); a finding **rejects** the push with a clear reason,
  while a clean push is **relayed to the upstream untouched** (same SHA, author,
  signature). Invisible when clean - a clean push forwards in under a second.
- Stdlib frames grouped into kits - `core` (catastrophic-prevention: hardcoded
  credentials, private keys, `rm -rf` of protected paths, force-push to main,
  migration/ schema-drift guards, …) plus web-app, cf-pages, cf-workers,
  security-strict, and encoding-strict.
- Per-repo policy: enable/disable frames + kits, per-frame severity overrides,
  per-finding whitelist exemptions, and protected-ref patterns (e.g.
  `refs/heads/*` to gate every branch).
- Observe mode: record would-blocks without rejecting, for measuring an agent
  before you enforce.
- Custom RE2 regex linters, authored from the dashboard, run alongside the
  stdlib frames.

### Three-places model + relay

- Your machine pushes to the **gateway** over SSH (key auth, port 2222); only the
  gateway holds the upstream credential and relays clean pushes to your real host
  (GitHub / Gitea / GitLab) over HTTPS + a token - works for public **and**
  private repos.
- Registering a repo whose upstream already has history mirrors it into the
  gateway automatically; a per-row **Sync from upstream** re-mirrors on demand.

### Auto-PR / webhook rail (the agent fix-loop)

- A rejected push posts a structured comment on the upstream PR **and** fires a
  webhook with the same JSON, so an agent (Claude Code, Cursor, Copilot, custom
  CI) reads the rejection and fixes itself.
- Per-PR fix-loop: attempt counter `N/M`, bot rotation, and a sticky comment that
  flips to **✅ All findings resolved** on a clean push; loop guardrails
  (max-attempts, same-finding fast-rotation, cooldown).
- Durable delivery (queue + background daemon with backoff → deadletter). The
  dashboard **surfaces delivery errors with an actionable hint** - e.g. an HTTP
  403 names the missing token scope per host (GitHub `repo` / Issues + Pull
  requests; Gitea `write:issue`; GitLab `api`) - plus a **Retry now** button that
  resets the backoff and re-queues deadlettered records.

### Dashboard

- Live decision feed (filter by repo/severity, day separators, JSONL/CSV export,
  retention-aware paging), stats + time-saved, server-rendered agent reports,
  repos (register / archive / delete-permanently / edit upstream + protected
  refs), policy (frames / custom linters / whitelist), Auto-PR
  (dashboard / repos / activity / setup), health, settings, and per-page help.
- Single-admin auth: bcrypt + server-side sessions + a first-run setup token.

### Agent analytics API

- Read-only analytics over the decision log, bearer-token authed: a REST surface
  under `/api/v1/` and an MCP endpoint (JSON-RPC over HTTP) exposing the same
  seven tools - `gate_stats`, `bounce_rate`, `top_rules`, `recurring_findings`,
  `decisions`, `time_saved`, `what_changed`.

### Install + operations

- Combined container (sshd + dashboard supervised by s6-overlay) and a bare-metal
  install path; persistent volumes for the bare repos, config, and SSH state.
- Periodic maintenance: `git gc`, decision-log + events retention, session / tmp /
  deadletter self-cleanup, and unattended security upgrades.
- One-command public deployment via `gateway tls-setup` (Caddy + automatic TLS).
- Optional scoped per-key access (deny-by-default forced-command shell) for
  multi-tenant gateways.

### Security model

- Forced-command SSH shell: command parse + verb whitelist + symlink-safe,
  root-confined repo resolution, with an optional per-key ACL. The gate runs on a
  box the agent can't reach and holds the sole upstream credential; commits relay
  byte-for-byte. A `receive.maxInputSize` cap closes the disk-fill DoS vector.
- Source is licensed under PolyForm-Noncommercial-1.0.0 (free for non-commercial
  use; see the README for commercial licensing).
