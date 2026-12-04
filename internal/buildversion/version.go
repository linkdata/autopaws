// Package buildversion resolves the version of an AutoPaws executable.
package buildversion

import "runtime/debug"

// Current honors the release stamp and uses Go's module version for source builds.
func Current(fallback string) string {
	if fallback == "devel" {
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
			return info.Main.Version
		}
	}
	return fallback
}
