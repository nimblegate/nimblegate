// SPDX-License-Identifier: AGPL-3.0-only

package whitelist

import (
	"regexp"

	"nimblegate/internal/glob"
)

// compileGlob wraps internal/glob.Compile so the call site stays the same
// after the shared glob package was extracted.
func compileGlob(g string) (*regexp.Regexp, error) {
	return glob.Compile(g)
}
