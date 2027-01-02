package updater

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

const (
	downloadTimeout      = 2 * time.Minute
	progressMinStepBytes = 64 << 10
	copyBufSize          = 32 << 10
)

// DownloadAndVerify streams asset.DownloadURL into a temporary file inside destDir,
// enforces MaxDownloadBytes, verifies the exact SHA-256 digest, and returns the temp path.
func DownloadAndVerify(ctx context.Context, client *http.Client, asset ReleaseAsset, destDir string, onProgress func(downloaded, total int64)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	expected, err := normalizeSHA256Hex(asset.SHA256)
	if err != nil {
		return "", fmt.Errorf("invalid expected SHA-256: %w", err)
	}
	if asset.Size < 0 || asset.Size > MaxDownloadBytes {
		return "", fmt.Errorf("invalid asset size: %d", asset.Size)
	}
	if err := validateDestDir(destDir); err != nil {
		return "", err
	}
	client, cleanup, err := resolveDownloadClient(client, asset.DownloadURL)
	if err != nil {
		return "", err
	}
	defer cleanup()
	return downloadToVerifiedTemp(ctx, client, asset, expected, destDir, onProgress)
}

func validateDestDir(destDir string) error {
	if err := checkNoSymAncest(destDir); err != nil {
		return fmt.Errorf("destination directory unsafe: %w", err)
	}
	info, err := os.Lstat(destDir)
	if err != nil {
		return fmt.Errorf("stat destination directory: %w", err)
	}
	if rp, rpErr := isReparsePoint(destDir); rpErr != nil || rp || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("destination must be a real non-symlink directory")
	}
	return nil
}

func resolveDownloadClient(client *http.Client, downloadURL string) (*http.Client, func(), error) {
	if client == nil {
		if err := validateRepoURL(downloadURL, githubDownloadPrefix, "release download URL"); err != nil {
			return nil, nil, err
		}
		c, tr := newSafeClient(downloadTimeout, checkDownloadRedirect)
		return c, tr.CloseIdleConnections, nil
	}
	if client.CheckRedirect == nil {
		cloned := *client
		cloned.CheckRedirect = checkDownloadRedirect
		return &cloned, func() {}, nil
	}
	return client, func() {}, nil
}

func downloadToVerifiedTemp(ctx context.Context, client *http.Client, asset ReleaseAsset, expected, destDir string, onProgress func(downloaded, total int64)) (string, error) {
	if client.Timeout == 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, downloadTimeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.DownloadURL, nil)
	if err != nil {
		return "", fmt.Errorf("build download request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download update: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		drainBody(resp.Body)
		return "", fmt.Errorf("unexpected download status: %d", resp.StatusCode)
	}
	if resp.ContentLength > MaxDownloadBytes {
		return "", fmt.Errorf("download exceeds %d bytes", MaxDownloadBytes)
	}
	if resp.ContentLength > 0 && asset.Size > 0 && resp.ContentLength != asset.Size {
		return "", fmt.Errorf("download content length %d does not match expected asset size %d", resp.ContentLength, asset.Size)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = asset.Size
	}
	return streamAndVerifyTemp(ctx, resp.Body, destDir, expected, total, onProgress)
}

func streamAndVerifyTemp(ctx context.Context, body io.Reader, destDir, expected string, total int64, onProgress func(downloaded, total int64)) (string, error) {
	tmp, err := os.CreateTemp(destDir, ".spotify-ipfinder-update-*.exe.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp update file: %w", err)
	}
	tmpPath, keep := tmp.Name(), false
	defer func() {
		if !keep {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	gotHash, err := copyWithHashAndProgress(ctx, tmp, body, total, onProgress)
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(expected)) != 1 {
		return "", fmt.Errorf("SHA-256 verification failed: got %s, want %s", gotHash, expected)
	}
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("sync temp update file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp update file: %w", err)
	}
	keep = true
	return tmpPath, nil
}

func copyWithHashAndProgress(ctx context.Context, dst io.Writer, src io.Reader, total int64, onProgress func(downloaded, total int64)) (string, error) {
	limited := io.LimitReader(src, MaxDownloadBytes+1)
	hasher, buf := sha256.New(), make([]byte, copyBufSize)
	var downloaded, lastReported int64
	lastPct := -1
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, readErr := limited.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > MaxDownloadBytes {
				return "", fmt.Errorf("download exceeds %d bytes", MaxDownloadBytes)
			}
			chunk := buf[:n]
			if _, err := dst.Write(chunk); err != nil {
				return "", fmt.Errorf("write temp update file: %w", err)
			}
			_, _ = hasher.Write(chunk)
			lastReported, lastPct = reportDownloadProgress(onProgress, downloaded, total, lastReported, lastPct)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", fmt.Errorf("read update stream: %w", readErr)
		}
	}
	if onProgress != nil && downloaded != lastReported {
		onProgress(downloaded, total)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func reportDownloadProgress(onProgress func(downloaded, total int64), downloaded, total, lastReported int64, lastPct int) (int64, int) {
	if onProgress == nil {
		return lastReported, lastPct
	}
	pct := -1
	if total > 0 {
		pct = int(min(downloaded*100/total, 100))
	}
	if downloaded-lastReported >= progressMinStepBytes || (total > 0 && pct > lastPct) {
		onProgress(downloaded, total)
		return downloaded, pct
	}
	return lastReported, lastPct
}
