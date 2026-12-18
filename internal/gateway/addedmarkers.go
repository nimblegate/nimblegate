// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"bufio"
	"context"
	"fmt"
	"strconv"
	"strings"

	"nimblegate/internal/engine"
	"nimblegate/internal/linters"
)

// MarkerKind marks a suppression that came from an appframes:disable marker
// the push added, not from the operator's whitelist.
const MarkerKind = "marker"

// emptyTreeSHA is git's well-known empty tree: the base when a new branch
// has nothing to be compared with.
const emptyTreeSHA = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

const (
	addedMarkersMaxLine  = 1 << 20  // a longer diff line is generated content, not a marker
	addedMarkersMaxBytes = 64 << 20 // stop reading the diff after this much
)

// markerRunsFunc reports whether a marker's frame or linter runs on this repo;
// a marker for something switched off hides nothing.
func markerRunsFunc(policyRoot, repo string) func(string) bool {
	if policyRoot == "" {
		return func(string) bool { return true }
	}
	fp, _ := LoadFramePolicy(policyRoot, repo)
	lint := map[string]bool{}
	if lp, err := LoadLinterPolicy(policyRoot, repo); err == nil {
		for _, id := range linters.EnabledIDs(lp.Linters) {
			lint[id] = true
		}
	}
	return func(id string) bool { return lint[id] || engine.FrameEnabled(id, fp.Enabled) }
}

// addedMarkers lists the disable markers a ref update adds: lines added
// between the old tip and the new one (a new branch is compared with the
// repo's default branch, or with nothing when there is none). Markers the
// repo already carried are not reported again.
func addedMarkers(ctx context.Context, gitDir string, r RefUpdate, runs func(string) bool) ([]Suppression, error) {
	base := r.OldRev
	if base == zeroRev {
		base = emptyTreeSHA
		if mb, err := gitBareContext(ctx, gitDir, "merge-base", "--end-of-options", "HEAD", r.NewRev).Output(); err == nil {
			if s := strings.TrimSpace(string(mb)); s != "" {
				base = s
			}
		}
	}
	cmd := gitBareContext(ctx, gitDir, "diff", "--no-color", "--no-ext-diff", "--no-renames", "-U0", "--end-of-options", base, r.NewRev)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	found, read := parseAddedMarkers(out, runs)
	if read >= addedMarkersMaxBytes {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return found, nil
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("git diff %s..%s: %w", base, r.NewRev, err)
	}
	return found, nil
}

// parseAddedMarkers reads a -U0 diff and returns one suppression per added
// line whose marker owns the line and names something that runs.
func parseAddedMarkers(diff interface{ Read([]byte) (int, error) }, runs func(string) bool) ([]Suppression, int) {
	sc := bufio.NewScanner(diff)
	sc.Buffer(make([]byte, 64*1024), addedMarkersMaxLine)
	var (
		out      []Suppression
		file     string
		skip     bool
		inHeader bool // between "diff --git" and the first hunk; a content line can start with "+++" too
		line     int
		total    int
	)
	for sc.Scan() {
		t := sc.Text()
		total += len(t) + 1
		if total >= addedMarkersMaxBytes {
			break
		}
		switch {
		case strings.HasPrefix(t, "diff --git "):
			inHeader, skip = true, true
		case inHeader && strings.HasPrefix(t, "+++ "):
			name := strings.TrimPrefix(t, "+++ ")
			file, skip = strings.TrimPrefix(name, "b/"), name == "/dev/null"
			skip = skip || engine.MarkerDataFile(file)
		case strings.HasPrefix(t, "@@ "):
			inHeader = false
			line = hunkNewStart(t)
		case !inHeader && strings.HasPrefix(t, "+"):
			if !skip {
				if id, next, ok := engine.DisableMarkerOnLine(t[1:]); ok && runs(id) {
					form := "whole file"
					if next {
						form = "next line"
					}
					out = append(out, Suppression{Frame: id, File: file, Label: fmt.Sprintf("marker added at line %d (%s)", line, form), Kind: MarkerKind})
				}
			}
			line++
		}
	}
	return out, total
}

// hunkNewStart reads the new-side start line from "@@ -a,b +c,d @@".
func hunkNewStart(h string) int {
	i := strings.Index(h, " +")
	if i < 0 {
		return 0
	}
	f := h[i+2:]
	if j := strings.IndexAny(f, ", "); j >= 0 {
		f = f[:j]
	}
	n, _ := strconv.Atoi(f)
	return n
}
