// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"path/filepath"
	"regexp"
	"strings"
)

// markerCommentOpeners are the comment starts a disable marker may sit behind.
var markerCommentOpeners = []string{"//", "#", "--", "/*", "<!--"}

// MarkerText strips what may stand in front of a disable marker on its line:
// whitespace, a leading BOM and one comment opener. A line invokes a marker
// only when the result starts with it; a marker quoted mid-line is an
// example, not an invocation.
func MarkerText(line string) string {
	// A leading BOM is not whitespace to TrimSpace, and the no-bom frame's
	// own opt-out necessarily sits on a line that starts with one.
	trimmed := strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
	for _, opener := range markerCommentOpeners {
		if strings.HasPrefix(trimmed, opener) {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, opener))
		}
	}
	return trimmed
}

var ownedMarkerRe = regexp.MustCompile(`^appframes:disable(-next-line)?\s+([a-z0-9][a-z0-9-]*/[A-Za-z0-9][A-Za-z0-9-]*)`)

// DisableMarkerOnLine reports the frame a line's disable marker names, and
// whether it is the next-line form, when the marker owns the line.
func DisableMarkerOnLine(line string) (frameID string, nextLine bool, ok bool) {
	m := ownedMarkerRe.FindStringSubmatch(MarkerText(line))
	if m == nil {
		return "", false, false
	}
	return m[2], m[1] != "", true
}

// MarkerDataFile reports file types that carry frame IDs as data rather than
// as suppressions (audit logs, event streams, rendered dashboard pages).
func MarkerDataFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".log", ".jsonl", ".html", ".htm", ".map", ".svg", ".lock", ".sum":
		return true
	}
	return false
}

// FrameEnabled reports whether id is selected by an enabled list (exact IDs
// or "category/*"); an empty list selects every frame.
func FrameEnabled(id string, enabled []string) bool {
	return isFrameEnabled(id, enabled)
}
