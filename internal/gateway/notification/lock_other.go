// SPDX-License-Identifier: AGPL-3.0-only

//go:build !unix

package notification

// LockFile is a no-op where flock is unavailable; the gateway runs on unix.
func LockFile(string) (func(), error) { return func() {}, nil }
