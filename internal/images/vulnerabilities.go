package images

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"release-assistant/internal/release"
)

const (
	roxReportType = "application/vnd.redhat.rox-report+json"
	maxRoxReport  = 8 << 20
)

type konfluxScanImage struct {
	manifest                    imageManifest
	base, digest, authorization string
}

// VerifyKonfluxImageDigest confirms the registry returned the manifest for the expected digest.
func (i *Inspector) VerifyKonfluxImageDigest(ctx context.Context, reference string) error {
	c := i.registry
	select {
	case c.probes <- struct{}{}:
		defer func() { <-c.probes }()
	case <-ctx.Done():
		return ctx.Err()
	}
	_, err := c.readKonfluxScanImage(ctx, reference)
	return err
}

func (c *registryClient) readKonfluxScanImage(ctx context.Context, reference string) (konfluxScanImage, error) {
	repository, digest, valid := splitReference(reference)
	if !valid || !strings.HasPrefix(reference, konfluxRepositoryPrefix) || !digestPattern.MatchString(digest) {
		return konfluxScanImage{}, errors.New("invalid Konflux scan image digest")
	}
	base := c.baseURL + "/v2/" + repository
	address := base + "/manifests/" + digest
	response, err := c.request(ctx, address, "", manifestAccept)
	if err != nil {
		return konfluxScanImage{}, err
	}
	authorization := ""
	if response.StatusCode == http.StatusUnauthorized {
		challenge := response.Header.Get("WWW-Authenticate")
		_ = response.Body.Close()
		token, err := c.registryToken(ctx, challenge, repository, false)
		if err != nil {
			return konfluxScanImage{}, err
		}
		authorization = "Bearer " + token
		response, err = c.request(ctx, address, authorization, manifestAccept)
		if err != nil {
			return konfluxScanImage{}, err
		}
	}
	raw, err := readScanContent(response, digest, maxRegistryBody)
	if err != nil {
		return konfluxScanImage{}, err
	}
	var image imageManifest
	if json.Unmarshal(raw, &image) != nil || !validManifest(image) {
		return konfluxScanImage{}, errors.New("invalid Konflux image manifest")
	}
	return konfluxScanImage{manifest: image, base: base, digest: digest, authorization: authorization}, nil
}

// ReadKonfluxScan reads the roxctl reports attached to each architecture of an immutable image.
func (i *Inspector) ReadKonfluxScan(ctx context.Context, reference string) ([]release.Vulnerability, error) {
	c := i.registry
	select {
	case c.probes <- struct{}{}:
		defer func() { <-c.probes }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	scan, err := c.readKonfluxScanImage(ctx, reference)
	if err != nil {
		return nil, err
	}
	image := scan.manifest
	subjects := []string{scan.digest}
	if len(image.Manifests) > 0 {
		subjects = subjects[:0]
		for _, manifest := range image.Manifests {
			var platform struct{ Architecture, OS string }
			if json.Unmarshal(manifest.Platform, &platform) != nil || platform.Architecture == "" || platform.OS == "" {
				return nil, errors.New("invalid Konflux image architecture")
			}
			if platform.Architecture != "unknown" && platform.OS != "unknown" {
				subjects = append(subjects, manifest.Digest)
			}
		}
		if len(subjects) == 0 {
			return nil, errors.New("no image architectures found")
		}
	}
	var findings []release.Vulnerability
	var issues []error
	seen := make(map[release.Vulnerability]struct{})
	for _, subject := range subjects {
		report, err := c.readRoxArtifact(ctx, scan.base, scan.authorization, subject)
		if err != nil {
			issues = append(issues, err)
			continue
		}
		for _, finding := range report {
			if _, duplicate := seen[finding]; !duplicate {
				seen[finding] = struct{}{}
				findings = append(findings, finding)
			}
		}
	}
	release.SortVulnerabilities(findings)
	return findings, errors.Join(issues...)
}

func (c *registryClient) readRoxArtifact(ctx context.Context, base, authorization, subject string) ([]release.Vulnerability, error) {
	response, err := c.request(ctx, base+"/referrers/"+subject+"?artifactType="+url.QueryEscape(roxReportType), authorization, manifestAccept)
	if err != nil {
		return nil, err
	}
	raw, err := readScanContent(response, "", maxRegistryBody)
	if err != nil {
		return nil, err
	}
	var index struct {
		SchemaVersion int
		Manifests     []struct {
			ArtifactType, Digest string
			Annotations          map[string]string
		}
	}
	if json.Unmarshal(raw, &index) != nil || index.SchemaVersion != 2 || index.Manifests == nil {
		return nil, errors.New("invalid scan artifact index")
	}
	var artifact, created string
	for _, descriptor := range index.Manifests {
		if descriptor.ArtifactType != roxReportType || !digestPattern.MatchString(descriptor.Digest) {
			continue
		}
		date := descriptor.Annotations["org.opencontainers.image.created"]
		if artifact == "" || cmp.Or(cmp.Compare(date, created), cmp.Compare(descriptor.Digest, artifact)) > 0 {
			artifact, created = descriptor.Digest, date
		}
	}
	if artifact == "" {
		return nil, errors.New("roxctl report is unavailable for an image architecture")
	}
	response, err = c.request(ctx, base+"/manifests/"+artifact, authorization, manifestAccept)
	if err != nil {
		return nil, err
	}
	raw, err = readScanContent(response, artifact, maxRegistryBody)
	if err != nil {
		return nil, err
	}
	var report struct {
		SchemaVersion int
		ArtifactType  string
		Subject       manifestDescriptor
		Layers        []manifestDescriptor
	}
	if json.Unmarshal(raw, &report) != nil || report.SchemaVersion != 2 || report.ArtifactType != roxReportType ||
		report.Subject.Digest != subject || len(report.Layers) != 1 || !validDescriptor(report.Layers[0]) ||
		report.Layers[0].MediaType != roxReportType || *report.Layers[0].Size > maxRoxReport {
		return nil, errors.New("roxctl artifact does not match the image architecture")
	}
	layer := report.Layers[0].Digest
	response, err = c.request(ctx, base+"/blobs/"+layer, authorization, roxReportType)
	if err != nil {
		return nil, err
	}
	switch response.StatusCode {
	case http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		location, err := response.Location()
		_ = response.Body.Close()
		if err != nil || location.Scheme != "https" || location.User != nil || location.Port() != "" ||
			!strings.HasPrefix(location.Hostname(), "cdn") || !strings.HasSuffix(location.Hostname(), ".quay.io") {
			return nil, errors.New("invalid Quay scan blob redirect")
		}
		// Quay signs the blob URL. Only the registry receives the registry token.
		response, err = c.request(ctx, location.String(), "", roxReportType)
		if err != nil {
			return nil, err
		}
	}
	raw, err = readScanContent(response, layer, maxRoxReport)
	if err != nil {
		return nil, err
	}
	return parseRoxReport(raw)
}

func readScanContent(response *http.Response, digest string, limit int64) ([]byte, error) {
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("scan evidence returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, errors.New("could not read complete scan evidence")
	}
	if digest != "" && fmt.Sprintf("sha256:%x", sha256.Sum256(body)) != digest {
		return nil, errors.New("scan evidence digest mismatch")
	}
	return body, nil
}

func parseRoxReport(data []byte) ([]release.Vulnerability, error) {
	var report struct {
		Findings []struct {
			CVE, Severity, FixedBy string
			Links                  []string
			Components             []struct {
				Component, Version string
			}
		} `json:"roxctl_new"`
	}
	if json.Unmarshal(data, &report) != nil || report.Findings == nil {
		return nil, errors.New("invalid Konflux roxctl report")
	}
	var findings []release.Vulnerability
	for _, row := range report.Findings {
		if row.CVE == "" || len(row.Components) == 0 {
			return nil, errors.New("incomplete Konflux roxctl finding")
		}
		severity := "Unknown"
		switch strings.TrimSuffix(row.Severity, "_VULNERABILITY_SEVERITY") {
		case "CRITICAL":
			severity = "Critical"
		case "IMPORTANT", "HIGH":
			severity = "Important"
		case "MODERATE", "MEDIUM":
			severity = "Moderate"
		case "LOW":
			severity = "Low"
		}
		var link string
		if len(row.Links) > 0 {
			link = row.Links[0]
		}
		for _, component := range row.Components {
			findings = append(findings, release.Vulnerability{
				ID: row.CVE, Severity: severity, Package: component.Component,
				Installed: component.Version, Fixed: row.FixedBy, URL: link,
			})
		}
	}
	return findings, nil
}
