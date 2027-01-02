// Package doctor provides read-only diagnostics, IPv6 leak checks, and release update checks.
package doctor

import (
	"context"
	"net/http"

	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
)

// LatestReleaseAPIURL is the GitHub REST endpoint for the latest release metadata.
const LatestReleaseAPIURL = updater.LatestReleaseAPIURL

// ReleaseInfo holds the subset of GitHub release metadata used for update checks.
type ReleaseInfo struct {
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
}

// ParseSemver delegates semantic version parsing to internal/updater.
func ParseSemver(v string) (major, minor, patch int, prerelease string, ok bool) {
	return updater.ParseSemver(v)
}

// CompareSemver delegates semantic version comparison to internal/updater.
func CompareSemver(current, latest string) int {
	return updater.CompareSemver(current, latest)
}

// CheckLatestRelease fetches release metadata via internal/updater and reports
// whether a newer install-ready stable release is available relative to
// currentVersion. When client is nil and apiURL is the default endpoint (or
// empty), it uses updater.NewReleaseChecker for Stage-1 HEAD redirect checks.
// Binaries are never downloaded.
func CheckLatestRelease(ctx context.Context, client *http.Client, apiURL, currentVersion string) (ReleaseInfo, bool, error) {
	if client == nil && (apiURL == "" || apiURL == LatestReleaseAPIURL) {
		if err := ctx.Err(); err != nil {
			return ReleaseInfo{}, false, err
		}
		checker := updater.NewReleaseChecker()
		defer checker.Close()
		asset, avail, err := checker.CheckLatest(ctx, currentVersion)
		if err != nil {
			return ReleaseInfo{}, false, err
		}
		return ReleaseInfo{
			TagName: asset.Tag,
			HTMLURL: asset.ReleaseURL,
		}, avail, nil
	}
	asset, avail, err := updater.FetchLatestAsset(ctx, client, apiURL, currentVersion)
	if err != nil {
		return ReleaseInfo{}, false, err
	}
	return ReleaseInfo{
		TagName: asset.Tag,
		HTMLURL: asset.ReleaseURL,
	}, avail, nil
}
