package updater

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

func (c *ReleaseChecker) tryStage1Redirect(ctx context.Context, client *http.Client, redirectURL, currentVersion string) (string, string, bool, error) {
	tag, canonicalURL, ok := fetchLatestTagRedirect(ctx, client, redirectURL)
	if ctx.Err() != nil {
		return "", "", false, ctx.Err()
	}
	if !ok {
		return "", "", false, nil
	}
	if CompareSemver(currentVersion, tag) >= 0 {
		return tag, canonicalURL, true, nil
	}
	if _, hit := c.lookupVerifiedCachedAsset(tag, currentVersion); hit {
		return tag, canonicalURL, true, nil
	}
	return "", "", false, nil
}

func fetchLatestTagRedirect(ctx context.Context, client *http.Client, redirectURL string) (string, string, bool) {
	if client.Timeout == 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, apiTimeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, redirectURL, nil)
	if err != nil {
		return "", "", false
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := noRedirectClient(client).Do(req)
	if err != nil {
		return "", "", false
	}
	defer func() { _ = resp.Body.Close() }()
	drainBody(resp.Body)
	if resp.StatusCode != http.StatusMovedPermanently && resp.StatusCode != http.StatusFound {
		return "", "", false
	}
	return parseLatestTagLocation(resp.Header.Get("Location"))
}

func parseLatestTagLocation(loc string) (string, string, bool) {
	if winutil.HasControlChars(loc) {
		return "", "", false
	}
	raw := strings.TrimSpace(loc)
	if raw == "" || strings.Contains(raw, `"`) {
		return "", "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", "", false
	}
	if u.Scheme != "" || u.Host != "" {
		if !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Host, "github.com") {
			return "", "", false
		}
	}
	if !hasSafePathPrefix(u.Path, githubTagPathPrefix) {
		return "", "", false
	}
	tag := strings.TrimPrefix(u.Path, githubTagPathPrefix)
	if tag == "" || strings.Contains(tag, "/") || winutil.HasControlChars(tag) {
		return "", "", false
	}
	sv, ok := parseSemver(tag)
	if !ok || sv.pre != "" {
		return "", "", false
	}
	return tag, "https://github.com" + githubTagPathPrefix + tag, true
}
