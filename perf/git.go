package perf

import (
	"os/exec"
	"strings"
	"time"
)

// gitMetadata returns the short commit and committer time when the harness was
// launched from a Git checkout. Container runs receive these through
// PERF_COMMIT and PERF_COMMIT_TIME because .git is not copied into the image.
func gitMetadata() (commit, when string) {
	if out, err := exec.Command("git", "rev-parse", "--short=8", "HEAD").Output(); err == nil {
		commit = strings.TrimSpace(string(out))
	}
	if out, err := exec.Command("git", "log", "-1", "--format=%cI").Output(); err == nil {
		when = strings.TrimSpace(string(out))
	}
	return commit, when
}

func formatCommitTime(raw string) string {
	if raw == "" {
		return "unknown"
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC().Format("2006-01-02 15:04 UTC")
	}
	return raw
}
