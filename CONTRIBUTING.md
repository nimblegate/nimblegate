# Contributing to nimblegate

Thanks for considering a contribution.

## What's welcome

- **New stdlib frames:** markdown + Go check function + positives/negatives testdata. See [writing your own frames](https://nimblegate.com/docs/frame-authoring) and the existing frames under `internal/stdlib/frames/` for the pattern.
- **Doc improvements:** especially the quickstart, frame catalog, and onboarding.
- **Bug fixes** with a reproducing test.
- **Performance improvements** with a before/after benchmark.

## What to discuss first

Ping me in an issue before:

- Major refactors of `internal/gateway/` or `internal/commands/`
- New external dependencies (the project deliberately stays stdlib-heavy)
- Anything that touches the agent-proof premise (audit log mutations, gate bypass paths, hook installation)

## Process

1. Fork + branch off `main`
2. `go test ./...` must pass before PR
3. Pre-commit gate runs the agent-proof checks; **don't** `--no-verify`
4. Co-author commits if you're agent-assisted (the project uses `Co-Authored-By: Claude Opus 4.7 <noreply@anthropic.com>` as the convention; substitute your agent / model if different)

## License

By contributing, you agree your contribution is licensed under the GNU Affero General Public License v3.0 only (`AGPL-3.0-only`), the project's license, and you grant the nimblegate project the right to also license your contribution under other terms, such as a commercial license for companies that cannot use AGPL software.

