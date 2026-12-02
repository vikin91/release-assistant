package github

import (
	"strings"

	"release-assistant/internal/release"
)

type pinPRDiff string

func exactPinDiff(raw string, paths map[string]bool) string {
	if !strings.HasPrefix(raw, "diff --git ") {
		return "-"
	}
	var changes []release.PinChange
	for _, entry := range strings.Split(strings.TrimPrefix(raw, "diff --git "), "\ndiff --git ") {
		lines := strings.Split(strings.TrimSuffix(entry, "\n"), "\n")
		path, _, found := strings.Cut(strings.TrimPrefix(lines[0], "a/"), " b/")
		if !found || !paths[path] || len(lines) < 7 || lines[0] != "a/"+path+" b/"+path ||
			!strings.HasPrefix(lines[1], "index ") || !strings.HasSuffix(lines[1], " 100644") ||
			lines[2] != "--- a/"+path || lines[3] != "+++ b/"+path || lines[4] != "@@ -1 +1 @@" {
			return "-"
		}
		before, rest, ok := diffPinLine(lines[5:], "-")
		if !ok {
			return "-"
		}
		after, rest, ok := diffPinLine(rest, "+")
		if !ok || len(rest) != 0 {
			return "-"
		}
		changes = append(changes, release.PinChange{Path: path, Before: before, After: after})
		delete(paths, path)
	}
	if len(paths) != 0 {
		return "-"
	}
	return release.PinSignature(changes)
}

func diffPinLine(lines []string, prefix string) (string, []string, bool) {
	if len(lines) == 0 || !strings.HasPrefix(lines[0], prefix) {
		return "", nil, false
	}
	text := strings.TrimPrefix(lines[0], prefix)
	lines = lines[1:]
	if len(lines) > 0 && lines[0] == "\\ No newline at end of file" {
		return text, lines[1:], true
	}
	return text + "\n", lines, true
}
