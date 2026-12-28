// SPDX-License-Identifier: AGPL-3.0-only

package upstream

import (
	"encoding/json"
	"strings"
	"unicode"
)

// maxErrDetail bounds the upstream's own error text kept in an error string.
const maxErrDetail = 200

// errDetail is what the upstream said about a refused request: the "message"
// field GitHub and Gitea both put in error bodies, and (GitHub) the permissions
// the call needed. Upstream text, so control characters are flattened and the
// length capped; renderers escape it like any other data. Empty when neither
// is present.
func errDetail(body []byte, needs string) string {
	var e struct {
		Message string `json:"message"`
	}
	out := ""
	if json.Unmarshal(body, &e) == nil {
		if m := flattenErrText(e.Message); m != "" {
			out = ": " + m
		}
	}
	if n := flattenErrText(needs); n != "" {
		out += " (needs: " + n + ")"
	}
	return out
}

func flattenErrText(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > maxErrDetail {
		s = string(r[:maxErrDetail]) + "..."
	}
	return s
}
