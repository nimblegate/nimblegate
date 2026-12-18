// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"strings"

	"nimblegate/internal/frames"
	"nimblegate/internal/whitelist"
)

// WhitelistEntriesID is the synthetic WARN for whitelist entries skipped at
// load because they name no frame or linter the policy defines.
const WhitelistEntriesID = "policy/unknown-whitelist-entries"

// WhitelistSkippedResults reports the whitelist's skipped entries; nil when
// there are none. Callers add it after the whitelist pass, so it cannot be
// whitelisted away.
func WhitelistSkippedResults(wl *whitelist.Whitelist) []CheckResult {
	skipped := wl.Skipped()
	if len(skipped) == 0 {
		return nil
	}
	return []CheckResult{{
		FrameID:  WhitelistEntriesID,
		Category: frames.Category("policy"),
		Outcome:  OutcomeWarn,
		Reason:   WhitelistSkippedMessage(skipped),
	}}
}

// WhitelistSkippedMessage names the skipped entries (sanitised, capped).
func WhitelistSkippedMessage(skipped []whitelist.Skipped) string {
	ids := make([]string, 0, len(skipped))
	for _, s := range skipped {
		ids = append(ids, s.Frame)
	}
	return "whitelist entries name no frame or linter and are inactive: " + strings.Join(PolicyEntryLabels(ids), ", ")
}
