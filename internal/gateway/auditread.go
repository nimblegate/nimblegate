// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"nimblegate/internal/gateway/notification"
)

// ReadDecisions discovers <policyRoot>/*/audit.log, tails the last tailPerRepo
// lines of each, parses the JSONL into AuditRecords, skips malformed lines.
// Fail-soft: unreadable/absent files yield nothing, never an error.
func ReadDecisions(policyRoot string, tailPerRepo int) []AuditRecord {
	matches, _ := filepath.Glob(filepath.Join(policyRoot, "*", "audit.log"))
	var out []AuditRecord
	for _, p := range matches {
		recs := tailParse(p, tailPerRepo)
		CorrelateNotificationStatus(filepath.Dir(p), recs)
		out = append(out, recs...)
	}
	return out
}

// CorrelateNotificationStatus recovers the live delivery state of each record's
// notification by cross-referencing its EventID against the repo's queue +
// deadletter files. The audit log is append-only and the daemon delivers
// asynchronously, so a record only stores "a notification fired (EventID)" at
// push time - the actual outcome is computed here at read time:
//
//	in deadletter file            → deadlettered
//	in queue file                 → still queued (left as-is)
//	delivered in outcomes file    → delivered (DeliveredAt = when)
//	dropped in outcomes file      → dropped (superseded by a resolution)
//	in none                       → unknown (pruned, or left before outcomes were recorded)
//
// "Delivered" means the delivery completed: the comment was posted, or the
// ref had no open PR and only the webhook fired.
func CorrelateNotificationStatus(repoDir string, recs []AuditRecord) {
	queued := notifIDSet(filepath.Join(repoDir, "pr-comment-queue.jsonl"))
	dead := notifIDSet(filepath.Join(repoDir, "pr-comment-deadletter.jsonl"))
	outcomes := notification.ReadOutcomes(filepath.Join(repoDir, notification.OutcomesFile))
	for i := range recs {
		n := recs[i].Notification
		if n == nil || n.EventID == "" {
			continue
		}
		// Respect any terminal state already written into the record.
		if n.Deadlettered || !n.DeliveredAt.IsZero() || n.InlineSucceeded {
			continue
		}
		o, hasOutcome := outcomes[n.EventID]
		switch {
		case dead[n.EventID]:
			n.Deadlettered = true
		case queued[n.EventID]:
			// still pending - leave as queued
		case hasOutcome && o.Outcome == notification.OutcomeDelivered:
			n.DeliveredAt = o.At
		case hasOutcome && o.Outcome == notification.OutcomeDropped:
			n.Dropped = true
		default:
			n.Unknown = true
		}
	}
}

// notifIDSet reads a queue/deadletter .jsonl and returns the set of record IDs.
func notifIDSet(path string) map[string]bool {
	recs, _ := notification.ReadQueueRecords(path)
	if len(recs) == 0 {
		return nil
	}
	m := make(map[string]bool, len(recs))
	for _, r := range recs {
		m[r.ID] = true
	}
	return m
}

// tailParse keeps the last n lines (memory-bounded ring buffer) and parses them.
func tailParse(path string, n int) []AuditRecord {
	if n <= 0 {
		n = 500
	}
	lines, err := tailLines(path, n)
	if err != nil {
		return nil
	}
	recs := make([]AuditRecord, 0, len(lines))
	for _, line := range lines {
		var r AuditRecord
		if json.Unmarshal(line, &r) == nil {
			recs = append(recs, r)
		}
	}
	return recs
}

// tailLines returns the last n non-blank lines of a file, reading backwards
// from its end: the feed polls every few seconds, and reading whole audit
// logs on each poll cost minutes of CPU an hour on a gateway with many repos.
func tailLines(path string, n int) ([][]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const chunk = 64 * 1024
	var (
		buf  []byte
		pos  = fi.Size()
		read = make([]byte, chunk)
		out  [][]byte
	)
	for {
		if pos > 0 {
			sz := int64(chunk)
			if pos < sz {
				sz = pos
			}
			pos -= sz
			if _, err := f.ReadAt(read[:sz], pos); err != nil {
				return nil, err
			}
			buf = append(append([]byte{}, read[:sz]...), buf...)
		}
		parts := bytes.Split(buf, []byte("\n"))
		// Before the start of the file is reached, the first part may be cut
		// mid-line by the chunk boundary: only whole lines count.
		if pos > 0 {
			parts = parts[1:]
		}
		out = out[:0]
		for _, l := range parts {
			if len(bytes.TrimSpace(l)) > 0 {
				out = append(out, l)
			}
		}
		if pos == 0 || len(out) >= n {
			break
		}
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out, nil
}

// ReadDecisionsBefore is ReadDecisions with a time cursor for backward paging.
// before.IsZero() → newest tailPerRepo per repo (identical to ReadDecisions).
// Otherwise → the newest tailPerRepo records per repo whose Time is strictly
// before `before`. Fail-soft like ReadDecisions.
func ReadDecisionsBefore(policyRoot string, before time.Time, tailPerRepo int) []AuditRecord {
	if before.IsZero() {
		return ReadDecisions(policyRoot, tailPerRepo)
	}
	matches, _ := filepath.Glob(filepath.Join(policyRoot, "*", "audit.log"))
	var out []AuditRecord
	for _, p := range matches {
		recs := parseFilteredBefore(p, before, tailPerRepo)
		CorrelateNotificationStatus(filepath.Dir(p), recs)
		out = append(out, recs...)
	}
	return out
}

// parseFilteredBefore scans the whole file (records older-than-before are not
// at the tail), parses each line, and keeps the newest n records with
// Time < before via a ring buffer. Malformed lines are skipped (read path -
// unlike the retention path, a reader simply can't render an unparseable line).
// Memory is bounded by n; time is O(file), acceptable because retention bounds
// file size. A tail-from-end optimization is a later concern (spec: correctness first).
func parseFilteredBefore(path string, before time.Time, n int) []AuditRecord {
	if n <= 0 {
		n = 500
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	ring := make([]AuditRecord, 0, n)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var r AuditRecord
		if json.Unmarshal(line, &r) != nil {
			continue
		}
		if !r.Time.Before(before) {
			continue
		}
		if len(ring) == n {
			ring = ring[1:]
		}
		ring = append(ring, r)
	}
	return ring
}
