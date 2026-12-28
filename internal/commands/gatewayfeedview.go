// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"fmt"
	"hash/fnv"
	"regexp"
	"strings"

	"nimblegate/internal/gateway"
)

// Helpers for the Feed rows: counts for the BLOCK/WARN columns, findings
// grouped by rule for the popover, and a popover id that stays the same
// across the 5 s refresh so the page can tell which row a popover belongs to.

func feedCount(fs []gateway.Finding, kind string) int {
	n := 0
	for _, f := range fs {
		switch {
		case kind == "block" && (f.Severity == "BLOCK" || f.Severity == "ERROR"),
			kind == "warn" && f.Severity == "WARN":
			n++
		}
	}
	return n
}

func feedPopID(r gateway.DecisionRow) string {
	h := fnv.New64a()
	fmt.Fprintf(h, "%d|%s|%s", r.Time.UnixNano(), r.Repo, strings.Join(r.Refs, ","))
	return fmt.Sprintf("fp%x", h.Sum64())
}

// feedHasDetails says whether a row has anything for a popover to show.
func feedHasDetails(r gateway.DecisionRow) bool {
	return len(r.Findings) > 0 || len(r.Suppressed) > 0 || len(r.Messages) > 0 || len(r.Overlaps) > 0 ||
		r.NotificationStatus != nil || r.ActiveLoop != nil || r.NotifOff != nil || len(r.RefDisplays) > 1
}

type feedItem struct {
	Loc, Msg string
}

type feedGroup struct {
	ID, Severity, Origin string
	Items                []feedItem
}

var feedSevRank = map[string]int{"BLOCK": 0, "ERROR": 1, "WARN": 2, "INFO": 3}

// feedGroups puts findings of the same rule together, most severe rule first,
// and splits each "path:line - message" into its location and text.
func feedGroups(fs []gateway.Finding) []feedGroup {
	var out []feedGroup
	at := map[string]int{}
	for _, f := range fs {
		k := f.Severity + "|" + f.ID
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, feedGroup{ID: f.ID, Severity: f.Severity, Origin: f.Origin})
		}
		loc, msg := feedSplit(f.Message)
		out[i].Items = append(out[i].Items, feedItem{Loc: loc, Msg: msg})
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && feedSevRank[out[j].Severity] < feedSevRank[out[j-1].Severity]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// feedLocRe is a leading path:line (or path:line:col), then " - ", " : ",
// a space or the end: the shapes frames and linters write.
var feedLocRe = regexp.MustCompile(`^(\S+?:\d+(?::\d+)?)(?:\s+[-:]\s+|\s+|$)`)

func feedSplit(m string) (loc, msg string) {
	if g := feedLocRe.FindStringSubmatch(m); g != nil {
		return g[1], m[len(g[0]):]
	}
	if i := strings.Index(m, " - "); i > 0 && !strings.ContainsAny(m[:i], " \t") {
		return m[:i], m[i+3:]
	}
	return "", m
}

// feedFirst is the findings column summary: the most severe rule; feedMore
// is how many more rules the popover holds.
func feedFirst(fs []gateway.Finding) string {
	if g := feedGroups(fs); len(g) > 0 {
		return g[0].ID
	}
	return ""
}

func feedMore(fs []gateway.Finding) int {
	if g := feedGroups(fs); len(g) > 1 {
		return len(g) - 1
	}
	return 0
}

func feedShortRef(ref string) string {
	return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/tags/")
}

// feedNotif is the short pill text for a push's PR comment status; the full
// message stays in the tooltip and the popover.
func feedNotif(n *gateway.NotificationStatusView) ovPill {
	switch n.Indicator {
	case "delivered":
		return ovPill{"PR comment", "gw-pill-info gw-pill-plain"}
	case "deadlettered":
		return ovPill{"PR comment failed", "gw-pill-block"}
	case "dropped":
		return ovPill{"PR comment dropped", "gw-pill-plain"}
	case "unknown":
		return ovPill{"PR comment unknown", "gw-pill-plain"}
	}
	return ovPill{"PR comment queued", "gw-pill-plain"}
}

func feedDecision(r gateway.DecisionRow) ovPill {
	switch {
	case r.Observed:
		return ovPill{"observed", "gw-pill-warn"}
	case r.Accept:
		return ovPill{"accept", "gw-pill-ok"}
	}
	return ovPill{"reject", "gw-pill-block"}
}
