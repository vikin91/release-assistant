// Package conforma reads developer policy results for verified image digests.
package conforma

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"path"
	"slices"
	"strings"

	"release-assistant/internal/release"
)

type (
	// Reader supplies policy findings independently of the primary image scan.
	Reader interface {
		ReadConformaReport(context.Context, int64, string, string, string) release.ConformaReport
	}

	// Client interprets the JSON emitted by the Konflux developer policy task.
	Client struct {
		readStepLog func(context.Context, int64, string, string, string) ([]byte, error)
	}
)

// New injects access to the report-json step of the policy task.
func New(readStepLog func(context.Context, int64, string, string, string) ([]byte, error)) *Client {
	return &Client{readStepLog: readStepLog}
}

// ReadConformaReport returns a policy report only when its subject matches the image.
func (c *Client) ReadConformaReport(ctx context.Context, appID int64, runURL, repository, digest string) release.ConformaReport {
	if digest == "" {
		return release.ConformaReport{}
	}
	location, err := url.Parse(runURL)
	if err != nil || !strings.HasPrefix(path.Base(location.Path), "acs-conforma-dev-") {
		return release.ConformaReport{}
	}
	raw, err := c.readStepLog(ctx, appID, runURL, "verify", "report-json")
	if err != nil {
		return release.ConformaReport{}
	}
	report := parseConformaReport(bytes.NewReader(raw), repository, digest)
	if report.Digest != "" {
		report.RunURL = runURL
	}
	return report
}

func parseConformaReport(body io.Reader, repository, digest string) release.ConformaReport {
	type finding struct {
		Msg      string
		Metadata struct{ Code, Term string }
	}
	var raw struct {
		Components []struct {
			Name, ContainerImage string
			Violations, Warnings []finding
		}
	}
	decoder := json.NewDecoder(io.LimitReader(body, 8<<20))
	if err := decoder.Decode(&raw); err != nil {
		return release.ConformaReport{}
	}
	if _, err := decoder.Token(); err != io.EOF {
		return release.ConformaReport{}
	}
	var parent string
	for _, component := range raw.Components {
		if component.ContainerImage == repository+"@"+digest {
			parent = component.Name
			break
		}
	}
	if parent == "" {
		return release.ConformaReport{}
	}
	report := release.ConformaReport{Digest: digest}
	for _, component := range raw.Components {
		architecture := ""
		if component.Name != parent {
			platform, ok := strings.CutPrefix(component.Name, parent+"-sha256:")
			_, architecture, _ = strings.Cut(platform, "-")
			if !ok || architecture == "" || !strings.HasPrefix(component.ContainerImage, repository+"@sha256:") {
				continue
			}
		}
		for _, item := range slices.Concat(component.Violations, component.Warnings) {
			if strings.HasPrefix(item.Metadata.Code, "cve.") && strings.HasPrefix(item.Metadata.Term, "CVE-") {
				report.Findings = append(report.Findings, release.ConformaFinding{ID: item.Metadata.Term, Architecture: architecture, Rule: item.Metadata.Code, Message: item.Msg})
			}
		}
	}
	slices.SortFunc(report.Findings, func(a, b release.ConformaFinding) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Architecture, b.Architecture), cmp.Compare(a.Rule, b.Rule))
	})
	report.Findings = slices.Compact(report.Findings)
	return report
}
