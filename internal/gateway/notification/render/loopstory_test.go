// SPDX-License-Identifier: AGPL-3.0-only

package render

import (
	"strings"
	"testing"
	"time"

	"nimblegate/internal/gateway/notification"
)

func at(min int) time.Time { return time.Date(2026, 12, 25, 9, min, 0, 0, time.UTC) }

func TestComment_escapesPipeInTableCells(t *testing.T) {
	n := notification.Notification{Event: "push.rejected", Decision: notification.DecisionInfo{Findings: []notification.Finding{
		{FrameID: "commands/curl-pipe-shell", Severity: "BLOCK", File: "scripts/install.sh", Line: 3, Message: "pipe-to-shell: curl|wget piped to shell\nsecond line"},
	}}}
	out := Comment(n)
	var row string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "| 🔴 BLOCK") {
			row = l
		}
	}
	if !strings.Contains(row, `curl\|wget piped to shell second line`) {
		t.Fatalf("row not escaped: %q", row)
	}
	if cells := strings.Count(strings.ReplaceAll(row, `\|`, ""), "|"); cells != 6 {
		t.Errorf("row has %d separators, want 6 (five columns): %q", cells, row)
	}
}

func TestComment_pauseNotice(t *testing.T) {
	until := at(43)
	upd := at(34)
	n := notification.Notification{
		Event:     "push.rejected",
		Push:      notification.PushInfo{Refs: []notification.RefInfo{{Name: "refs/heads/x", NewSHA: "40ba318124aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}},
		LoopState: &notification.LoopState{PRAttemptCount: 4, MaxAttempts: 5, PausedUntil: &until, PauseRule: "3 rejected pushes within 5 min"},
		UpdatedAt: &upd,
	}
	out := Comment(n)
	for _, want := range []string{
		"⏸ **Comments paused until 09:43 UTC** after 3 rejected pushes within 5 min.",
		"latest push 40ba318, which counts as the next attempt",
		"attempt 4/5 · updated 2026-12-25 09:34 UTC",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out[strings.Index(out, MarkerStart):], "3 rejected pushes") {
		t.Error("PauseRule leaked into the hidden data block")
	}
}

func resolvedWith(exhausted bool, held int) notification.Notification {
	ls := &notification.LoopState{PRAttemptCount: 4, MaxAttempts: 5, Exhausted: exhausted}
	for i, sha := range []string{"683bae2bca", "6c3c8a26b6", "fdefe9cb69", "f1871d43cb"} {
		ls.PreviousAttempts = append(ls.PreviousAttempts, notification.AttemptRecord{SHA: sha, Timestamp: at(10 + i), Frames: []string{"commands/curl-pipe-shell"}})
	}
	for i := 0; i < held; i++ {
		ls.HeldPushes = append(ls.HeldPushes, notification.AttemptRecord{SHA: "40ba318124", Timestamp: at(33), Frames: []string{"commands/curl-pipe-shell"}})
	}
	upd := at(50)
	return notification.Notification{Event: "push.resolved", Repo: notification.RepoInfo{Name: "test-repo"}, LoopState: ls, UpdatedAt: &upd,
		Push: notification.PushInfo{Refs: []notification.RefInfo{{Name: "refs/heads/apr"}}}}
}

func TestResolvedComment_keepsTheLoopStory(t *testing.T) {
	out := Comment(resolvedWith(false, 1))
	for _, want := range []string{
		"## ✅ All findings resolved",
		"Resolved on push 6 after 5 rejected pushes. The attempt limit (5) was reached at push 5; the comment for push 5 was held by the comment pause and never posted.",
		"<summary>▾ Rejected pushes (5)</summary>",
		"1. 683bae2 · 2026-12-25 09:10 UTC · `commands/curl-pipe-shell`",
		"5. 40ba318 · 2026-12-25 09:33 UTC · `commands/curl-pipe-shell` · comment held by the pause",
		"· updated 2026-12-25 09:50 UTC",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "attempt 4/5") {
		t.Error("resolved footer still shows the attempt counter")
	}
	if out := Comment(resolvedWith(false, 2)); !strings.Contains(out, "Resolved on push 7 after 6 rejected pushes. The attempt limit (5) was reached at push 5; the comments for pushes 5-6 were held by the comment pause and never posted.") {
		t.Errorf("two held pushes:\n%s", out)
	}
	if out := Comment(resolvedWith(true, 1)); !strings.Contains(out, "reached at push 5 and human review was requested.") {
		t.Errorf("exhausted loop not said:\n%s", out)
	}
	if out := Comment(resolvedWith(false, 0)); !strings.Contains(out, "Resolved on push 5 after 4 rejected pushes.\n") || strings.Contains(out, "attempt limit") {
		t.Errorf("under the limit:\n%s", out)
	}
	n := resolvedWith(false, 0)
	n.LoopState = nil
	if out := Comment(n); strings.Contains(out, "Resolved on push") {
		t.Error("story rendered without loop state")
	}
}
