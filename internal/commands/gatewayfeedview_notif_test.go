// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"testing"

	"nimblegate/internal/gateway"
)

// A comment the cooldown held and a resolution then dropped must not read
// "queued" forever.
func TestFeedNotif_everyIndicatorHasItsOwnLabel(t *testing.T) {
	want := map[string]string{
		"delivered":    "PR comment",
		"deadlettered": "PR comment failed",
		"dropped":      "PR comment dropped",
		"unknown":      "PR comment unknown",
		"queued":       "PR comment queued",
	}
	for ind, label := range want {
		if got := feedNotif(&gateway.NotificationStatusView{Indicator: ind}).Text; got != label {
			t.Errorf("%s: label %q, want %q", ind, got, label)
		}
	}
}
