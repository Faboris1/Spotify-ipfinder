package elevate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/fsutil"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

// WriteJSONAtomic marshals v as JSON and writes it to path via fsutil.AtomicWriteFile
// with bounded retry/backoff for transient AV locks, refusing symlinks, reparse
// points, and non-regular files.
func WriteJSONAtomic(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal json: %w", err)
	}
	return fsutil.AtomicWriteFile(path, data, fsutil.AtomicWriteOptions{
		Perm:        0o600,
		TempPrefix:  ".elevate-",
		RetryDelays: nil, // uses fsutil.DefaultRetryDelays
	})
}

func writeJSONTemp(f *os.File, data []byte) error {
	return fsutil.WriteSyncClose(f, data)
}

// ReadJSONBounded validates that path is absolute and non-UNC before touching
// the filesystem, reads a regular non-symlink/non-reparse file capped at
// maxBytes, and decodes its JSON payload into dst.
func ReadJSONBounded(path string, maxBytes int64, dst any) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" || winutil.IsUNCPath(trimmed) || !filepath.IsAbs(trimmed) {
		return fmt.Errorf("invalid JSON file path %q: must be absolute and non-UNC", path)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxJSONBytes
	}
	data, _, err := fsutil.ReadRegularFileLimited(trimmed, maxBytes)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("decode json %s: %w", trimmed, err)
	}
	return nil
}
