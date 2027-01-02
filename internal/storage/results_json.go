package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/fsutil"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	maxResultsJSONBytes = 5 << 20
	maxElapsedSec       = 86400
)

var utf8BOMBytes = []byte(winutil.UTF8BOM)

// ResultsSnapshot is the persisted outcome of the latest scan, consumed by the UI and watchdog.
type ResultsSnapshot struct {
	Timestamp    time.Time     `json:"timestamp"`
	TotalDomains int           `json:"total_domains"`
	MinPass      int           `json:"min_pass"`
	ElapsedSec   float64       `json:"elapsed_sec"`
	Results      []ResultEntry `json:"results"`
}

// SaveResultsJSON atomically writes snap as indented JSON to path.
func SaveResultsJSON(path string, snap ResultsSnapshot) error {
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("encode results snapshot: %w", err)
	}
	data = append(data, '\n')
	return writeStorageFile(path, data)
}

// LoadResultsJSON reads a snapshot written by SaveResultsJSON. A missing file returns the
// zero snapshot and a nil error. Symlinks, non-regular files and files over 5 MB are refused.
func LoadResultsJSON(path string) (ResultsSnapshot, error) {
	data, _, err := fsutil.ReadRegularFileLimited(path, maxResultsJSONBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ResultsSnapshot{}, nil
		}
		return ResultsSnapshot{}, fmt.Errorf("load results file %s: %w", path, err)
	}
	data = bytes.TrimPrefix(data, utf8BOMBytes)
	var snap ResultsSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ResultsSnapshot{}, fmt.Errorf("parse results file %s: %w", path, err)
	}
	sanitizeResultsSnapshot(&snap)
	return snap, nil
}

func sanitizeResultsSnapshot(snap *ResultsSnapshot) {
	snap.TotalDomains = max(snap.TotalDomains, 0)
	maxMinPass := snap.TotalDomains
	if maxMinPass == 0 {
		maxMinPass = domains.DefaultDomainCount(true)
	}
	snap.MinPass = min(max(snap.MinPass, 0), maxMinPass)
	if math.IsNaN(snap.ElapsedSec) || math.IsInf(snap.ElapsedSec, 0) || snap.ElapsedSec < 0 {
		snap.ElapsedSec = 0
	} else if snap.ElapsedSec > maxElapsedSec {
		snap.ElapsedSec = maxElapsedSec
	}
	if len(snap.Results) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(snap.Results))
	filtered := make([]ResultEntry, 0, len(snap.Results))
	for _, entry := range snap.Results {
		canonical, ok := parsePublicIPv4Token(entry.IP)
		if !ok {
			continue
		}
		if _, dup := seen[canonical]; dup {
			continue
		}
		seen[canonical] = struct{}{}
		entry.IP = canonical
		entry.TotalDomains = max(entry.TotalDomains, 0)
		entry.PassedCount = max(entry.PassedCount, 0)
		if entry.TotalDomains > 0 && entry.PassedCount > entry.TotalDomains {
			entry.PassedCount = entry.TotalDomains
		}
		entry.Latency = max(entry.Latency, 0)
		entry.PassedDomains = sanitizeDomainList(entry.PassedDomains)
		entry.FailedDomains = sanitizeDomainList(entry.FailedDomains)
		filtered = append(filtered, entry)
	}
	snap.Results = filtered
}

func isAlreadyCleanDomains(in []string) bool {
	for i, raw := range in {
		if raw == "" || strings.HasSuffix(raw, ".") || !domains.IsSpotifyHostname(raw) {
			return false
		}
		if raw != strings.ToLower(strings.TrimSpace(raw)) || slices.Contains(in[:i], raw) {
			return false
		}
	}
	return true
}

func sanitizeDomainList(in []string) []string {
	if len(in) == 0 || isAlreadyCleanDomains(in) {
		return in
	}
	out := make([]string, 0, len(in))
	var seen map[string]struct{}
	if len(in) > 8 {
		seen = make(map[string]struct{}, len(in))
	}
	for _, raw := range in {
		d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
		if !domains.IsSpotifyHostname(d) {
			continue
		}
		if seen != nil {
			if _, dup := seen[d]; dup {
				continue
			}
			seen[d] = struct{}{}
		} else if slices.Contains(out, d) {
			continue
		}
		out = append(out, d)
	}
	return out
}
