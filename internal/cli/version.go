package cli

import "runtime/debug"
import "github.com/3arc-dev/shiori/internal/release"

// buildVersion is embedded by the distribution build
// (-ldflags "-X github.com/3arc-dev/shiori/internal/cli.buildVersion=<value>").
var buildVersion string

// Version identifies the running binary. The distribution build embeds the
// release value; plain go build falls back to the VCS revision so that a
// dev binary can still be told apart from the installed app.
func Version() string {
	if release.Version != "" {
		return release.Version
	}
	if buildVersion != "" {
		return buildVersion
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && setting.Value != "" {
				rev := setting.Value
				if len(rev) > 12 {
					rev = rev[:12]
				}
				return "dev-" + rev
			}
		}
	}
	return "unknown"
}
