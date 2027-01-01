package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

const maxResultsJSONBytes = 5 << 20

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
	return atomicWriteFile(path, data, 0644)
}

// LoadResultsJSON reads a snapshot written by SaveResultsJSON. A missing file returns the
// zero snapshot and a nil error. Symlinks, non-regular files and files over 5 MB are refused.
func LoadResultsJSON(path string) (ResultsSnapshot, error) {
	f, err := openRegularFile(path, "results file", maxResultsJSONBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ResultsSnapshot{}, nil
		}
		return ResultsSnapshot{}, fmt.Errorf("open results file %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxResultsJSONBytes+1))
	if err != nil {
		return ResultsSnapshot{}, fmt.Errorf("read results file %s: %w", path, err)
	}
	if len(data) > maxResultsJSONBytes {
		return ResultsSnapshot{}, fmt.Errorf("results file %s exceeds maximum allowed size (%d bytes)", path, maxResultsJSONBytes)
	}

	data = bytes.TrimPrefix(data, []byte(utf8BOM))
	var snap ResultsSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ResultsSnapshot{}, fmt.Errorf("parse results file %s: %w", path, err)
	}
	snap.TotalDomains = max(snap.TotalDomains, 0)
	if len(snap.Results) > 0 {
		filtered := make([]ResultEntry, 0, len(snap.Results))
		for _, entry := range snap.Results {
			canonical, ok := parsePublicIPv4Token(entry.IP)
			if !ok {
				continue
			}
			entry.IP = canonical
			entry.PassedCount = max(entry.PassedCount, 0)
			entry.TotalDomains = max(entry.TotalDomains, 0)
			entry.Latency = max(entry.Latency, 0)
			filtered = append(filtered, entry)
		}
		snap.Results = filtered
	}
	return snap, nil
}
