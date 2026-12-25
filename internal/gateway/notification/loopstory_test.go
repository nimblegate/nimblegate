// SPDX-License-Identifier: AGPL-3.0-only

package notification

import (
	"testing"
	"time"
)

func TestTransition_recordsBlockingFrames(t *testing.T) {
	f := []Finding{{FrameID: "commands/curl-pipe-shell", Severity: "BLOCK"}, {FrameID: "commands/curl-pipe-shell", Severity: "BLOCK"}, {FrameID: "documentation/dated-todo", Severity: "WARN"}}
	s := Transition(nil, RejectEvent{Findings: f, PushSHA: "a", Now: time.Now()}, LoopConfig{MaxAttempts: 5})
	s = Transition(&s, RejectEvent{Findings: f, PushSHA: "b", Now: time.Now()}, LoopConfig{MaxAttempts: 5})
	for _, h := range s.AttemptHistory {
		if len(h.Frames) != 1 || h.Frames[0] != "commands/curl-pipe-shell" {
			t.Errorf("attempt %d frames = %v", h.N, h.Frames)
		}
	}
}

func TestResolvedLoopState(t *testing.T) {
	st := PRState{LastEventID: "evt4", Loop: LoopCounters{AttemptCount: 2, MaxAttempts: 5, Exhausted: true},
		AttemptHistory: []HistoryEntry{{N: 1, SHA: "s1", Frames: []string{"x/y"}}, {N: 2, SHA: "s2"}}}
	rej := func(id, ev, sha string) QueueRecord {
		return QueueRecord{ID: id, Notification: Notification{Event: ev, Push: PushInfo{Refs: []RefInfo{{Name: "refs/heads/a", NewSHA: sha}}},
			Decision: DecisionInfo{Findings: []Finding{{FrameID: "x/y", Severity: "BLOCK"}}}}}
	}
	ls := ResolvedLoopState(st, []QueueRecord{rej("evt4", "push.rejected", "s2"), rej("evt5", "push.rejected", "s3"), rej("evt6", "push.observed", "s4")})
	if ls.PRAttemptCount != 2 || ls.MaxAttempts != 5 || !ls.Exhausted || len(ls.PreviousAttempts) != 2 || ls.PreviousAttempts[0].Frames[0] != "x/y" {
		t.Errorf("loop state = %+v", ls)
	}
	if len(ls.HeldPushes) != 1 || ls.HeldPushes[0].SHA != "s3" || ls.HeldPushes[0].Frames[0] != "x/y" {
		t.Errorf("held = %+v, want only s3 (evt4 is the counted attempt, evt6 is not a reject)", ls.HeldPushes)
	}
}
