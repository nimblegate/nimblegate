// SPDX-License-Identifier: AGPL-3.0-only

package config

// AppConfig is the parsed ~/.appframes/config.toml (cross-project defaults).
type AppConfig struct {
	DefaultSeverity string          `toml:"default_severity"`
	Triggers        map[string]bool `toml:"triggers"`
}
