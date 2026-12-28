# Overview

nimblegate sits between your AI agent's `git push` and your real upstream repo. This page shows the whole gateway on one screen; each item links to the page where you act on it. The clock in the header is the current time in the timezone chosen in [Settings → Display](/settings?tab=display).

## What is on it

- **Attention** - anything that needs you now: a repo whose relay to the upstream is failing, or a disk running out of space.
- **Tiles** - pushes today, how many repos deliver to their upstream, the gateway doctor checks (they load a moment after the page), and whether the relay service that holds hardened tokens is answering.
- **Repos** - the five most recently pushed repos with relay state, token mode (hardened, standard or none) and gate mode (enforce, observe or off); the count and **All repos** lead to [Repos](/repos) for the rest. Click a repo for its [Feed](/feed).
- **Recent pushes** - the last five decisions across all repos: how long ago, repo and branch, the commit (a link to it on the upstream when commit links are set in [Settings → Commit links](/settings?tab=links)), and the outcome.
- **Charts** - pushes per day for two weeks (accepted blue, rejected orange), the frames with the most findings in 30 days, and when pushes happen by weekday and hour over four weeks, in gateway time. Each chart has a "Show as table" view with the numbers; on a narrow screen a wide table scrolls sideways inside its panel.
- **Open auto-PR loops** and the **Gateway** panel: disk use, version, SSH keys and the last maintenance run.

The page refreshes itself every minute.

## Where to start

- **First time setting up?** Add an SSH key at [SSH keys](/ssh-keys), register a repo at [Repos](/repos), then refine its rules at [Policy](/policy).
- **Watching pushes live?** [Feed](/feed) shows every decision as it happens; [Events](/events) is the raw audit log.
- **Measuring impact?** [Stats](/stats) shows time prevented and which rules pull their weight.

For depth: [Docs](https://nimblegate.com/docs/).
