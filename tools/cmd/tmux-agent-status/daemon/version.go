package daemon

import "runtime/debug"

// Normal go build and go install embed the Git revision. Development builds
// from the same dirty checkout can supply distinct stamps with -ldflags -X.
var buildVersion string

func version() string {
	if buildVersion != "" {
		return buildVersion
	}

	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "devel"
	}

	revision := "devel"
	suffix := ""

	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			if setting.Value == "true" {
				suffix = "-dirty"
			}
		}
	}

	return revision + suffix
}
