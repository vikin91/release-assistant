package web

import (
	"fmt"
	"strings"

	"release-assistant/internal/app"
	"release-assistant/internal/release"
)

func manualPinningCommand(req release.PinningRequest) string {
	if req.Head == "" || len(req.Changes) == 0 {
		return ""
	}
	var command strings.Builder
	fmt.Fprintf(&command, "(\n  set -e\n  branch=%s\n\n", pinningShellQuote(req.HeadBranch()))
	fmt.Fprintf(&command, "  git fetch origin %s\n", pinningShellQuote(req.Branch))
	fmt.Fprintf(&command, "  test \"$(git rev-parse FETCH_HEAD)\" = %s || {\n", pinningShellQuote(req.Head))
	command.WriteString("    echo 'The release branch changed. Refresh Release Assistant.' >&2\n    exit 1\n  }\n")
	command.WriteString("  git switch -c \"$branch\" FETCH_HEAD\n")
	paths, updates := writePinFiles(&command, req.Changes, "  ", "")
	fmt.Fprintf(&command, "  git commit -m %s -- %s\n", pinningShellQuote(req.Title()), strings.Join(paths, " "))
	command.WriteString("  git push origin \"HEAD:refs/heads/$branch\"\n")
	fmt.Fprintf(&command, "  gh pr create --repo %s --base %s --head \"$branch\" \\\n", pinningShellQuote(req.Repo), pinningShellQuote(req.Branch))
	fmt.Fprintf(&command, "    --title %s \\\n    --body %s\n)", pinningShellQuote(req.Title()), pinningShellQuote("Update "+strings.Join(updates, ", ")+"."))
	return command.String()
}

func manualPinningUpdateCommand(update app.PinningPRUpdate) string {
	req := update.Request
	if update.Problem != "" || update.Number <= 0 || !release.ValidRepo(req.Repo) ||
		!release.ValidRef(req.Branch) || !release.ValidRef(req.Head) ||
		!release.ValidRepo(update.HeadRepo) || !release.ValidRef(update.HeadRef) || len(req.Changes) == 0 {
		return ""
	}
	remote := "origin"
	if update.HeadRepo != req.Repo {
		remote = pinningShellQuote("https://github.com/" + update.HeadRepo + ".git")
	}
	var command strings.Builder
	command.WriteString("cdrox &&\n")
	fmt.Fprintf(&command, "branch=%s &&\n", pinningShellQuote(update.HeadRef))
	fmt.Fprintf(&command, "git fetch %s \"refs/heads/$branch\" &&\n", remote)
	fmt.Fprintf(&command, "test \"$(git rev-parse FETCH_HEAD)\" = %s &&\n", pinningShellQuote(req.Head))
	command.WriteString("git switch --detach FETCH_HEAD &&\n")
	paths, _ := writePinFiles(&command, req.Changes, "", " &&")
	fmt.Fprintf(&command, "git commit -m %s -- %s &&\n", pinningShellQuote(req.Title()), strings.Join(paths, " "))
	fmt.Fprintf(&command, "git push %s \"HEAD:refs/heads/$branch\"", remote)
	return command.String()
}

func writePinFiles(command *strings.Builder, changes []release.PinChange, indent, suffix string) (paths, updates []string) {
	for _, change := range changes {
		value, format := change.After, "%s"
		if trimmed, ok := strings.CutSuffix(value, "\r\n"); ok {
			value, format = trimmed, "%s\\r\\n"
		} else if trimmed, ok := strings.CutSuffix(value, "\n"); ok {
			value, format = trimmed, "%s\\n"
		}
		path := pinningShellQuote(change.Path)
		fmt.Fprintf(command, "%sprintf %s %s > %s%s\n", indent, pinningShellQuote(format), pinningShellQuote(value), path, suffix)
		paths = append(paths, path)
		updates = append(updates, fmt.Sprintf("%s from %s to %s", change.Path, strings.TrimSpace(change.Before), strings.TrimSpace(change.After)))
	}
	return paths, updates
}

func pinningShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
