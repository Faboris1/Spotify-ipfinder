package hosts

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	// RotatingBackupsDir is the subdirectory of the backup directory that holds
	// timestamped rotating hosts backups.
	RotatingBackupsDir = "backups"

	defaultKeepBackups   = 20
	rotatingTimeLayout   = "2006-01-02_150405"
	maxRotatingCollision = 10000
	maxBackupSeq         = math.MaxInt - 1
)

var (
	rotatingBackupRe = regexp.MustCompile(`^hosts_(\d{4}-\d{2}-\d{2}_\d{6})(?:_(\d+))?\.bak$`)
	warnPruneBackup  = func(dir string, err error) {
		fmt.Fprintf(os.Stderr, "warning: prune rotating backups in %s: %v\n", dir, err)
	}
)

func ensureBackups(backupDir string, raw []byte) error {
	return ensureBackupsWith(backupDir, raw, winutil.IsElevated, isProtectedBackupSubpath, EnsureProtectedDir)
}

func ensureBackupsWith(
	backupDir string,
	raw []byte,
	isElevated func() bool,
	isProtected func(string) bool,
	ensureDir func(string) error,
) error {
	if backupDir == "" {
		return errors.New("backupDir must not be empty")
	}
	if err := winutil.CheckNoSymlinkAncestors(backupDir); err != nil {
		return fmt.Errorf("validate backup directory %s: %w", backupDir, err)
	}
	if isElevated != nil && isElevated() && isProtected != nil && isProtected(backupDir) {
		if err := ensureDir(backupDir); err != nil {
			return fmt.Errorf("secure backup directory %s: %w", backupDir, err)
		}
	} else if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return fmt.Errorf("create backup directory %s: %w", backupDir, err)
	}

	origPath := filepath.Join(backupDir, OrigBackupName)
	if err := createOnceFile(origPath, raw, 0o600); err != nil {
		return fmt.Errorf("create original backup %s: %w", origPath, err)
	}

	latestPath := filepath.Join(backupDir, latestBackupName)
	if err := atomicWriteFile(latestPath, raw, 0o600); err != nil {
		return fmt.Errorf("write backup %s: %w", latestPath, err)
	}
	return nil
}

// createOnceFile atomically creates path with data only if it does not already exist.
func createOnceFile(path string, data []byte, perm os.FileMode) error {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return err
	}
	err := createExclusiveFile(path, data, perm)
	if errors.Is(err, os.ErrExist) {
		return verifyExistingOrigBackup(path)
	}
	return err
}

func createExclusiveFile(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if err := writeSyncClose(f, data, path); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// verifyExistingOrigBackup assumes CheckNoSymlinkAncestors(path) already ran.
func verifyExistingOrigBackup(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("existing backup %s is not a regular file", path)
	}
	if winutil.IsElevated() && isProtectedBackupSubpath(path) {
		return winutil.VerifyAdminOwnedFile(path)
	}
	return nil
}

// writeRotatingBackup stores raw as backups/hosts_YYYY-MM-DD_HHMMSS.bak inside
// backupDir (UTC timestamp, adding a _N suffix on same-second collisions) and
// prunes only matching rotating backups beyond the newest keep files.
// Pruning errors are non-fatal once the new backup has been written.
func writeRotatingBackup(backupDir string, raw []byte, now time.Time, keep int) error {
	if keep < 1 {
		keep = defaultKeepBackups
	}
	dir := filepath.Join(backupDir, RotatingBackupsDir)
	if err := prepareRotatingBackupDir(backupDir, dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("scan rotating backups in %s: %w", dir, err)
	}
	stamp := now.UTC().Format(rotatingTimeLayout)
	createdName, createdSeq, err := createUniqueBackupFromEntries(dir, stamp, raw, entries)
	if err != nil {
		return err
	}
	found := collectRotatingBackups(entries)
	found = append(found, rotatingBackup{name: createdName, stamp: stamp, seq: createdSeq})
	if err := pruneCollectedBackups(dir, found, keep); err != nil && warnPruneBackup != nil {
		warnPruneBackup(dir, err)
	}
	return nil
}

func prepareRotatingBackupDir(backupDir, dir string) error {
	if err := winutil.CheckNoSymlinkAncestors(dir); err != nil {
		return fmt.Errorf("validate rotating backup directory %s: %w", dir, err)
	}
	if winutil.IsElevated() && isProtectedBackupSubpath(backupDir) {
		if err := winutil.EnsureAdminOwnedDir(dir, true); err != nil {
			return fmt.Errorf("secure rotating backup directory %s: %w", dir, err)
		}
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create rotating backup directory %s: %w", dir, err)
	}
	return nil
}

func createUniqueBackup(dir, stamp string, raw []byte) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("scan rotating backups in %s: %w", dir, err)
	}
	_, _, err = createUniqueBackupFromEntries(dir, stamp, raw, entries)
	return err
}

func createUniqueBackupFromEntries(dir, stamp string, raw []byte, entries []os.DirEntry) (string, int, error) {
	start := nextBackupSeqFromEntries(entries, stamp)
	limit := start + maxRotatingCollision
	if limit > maxBackupSeq || limit < start {
		limit = maxBackupSeq
	}
	for n := start; n < limit; n++ {
		name := rotatingBackupName(stamp, n)
		path := filepath.Join(dir, name)
		err := createOnceFileStrict(path, raw)
		if err == nil {
			return name, n, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", 0, fmt.Errorf("write rotating backup %s: %w", path, err)
		}
	}
	return "", 0, fmt.Errorf("write rotating backup in %s: too many collisions", dir)
}

func rotatingBackupName(stamp string, seq int) string {
	if seq == 0 {
		return "hosts_" + stamp + ".bak"
	}
	return "hosts_" + stamp + "_" + strconv.Itoa(seq) + ".bak"
}

func parseBackupSeq(raw string) (int, bool) {
	if raw == "" {
		return 0, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n >= maxBackupSeq {
		return 0, false
	}
	return n, true
}

// nextBackupSeqFromEntries returns the first unused sequence for stamp, always
// greater than any existing one (including non-regular entries) so a pruned
// base name never makes a newer backup look older and O_EXCL never collides
// with an existing directory.
func nextBackupSeqFromEntries(entries []os.DirEntry, stamp string) int {
	next := 0
	for _, entry := range entries {
		m := rotatingBackupRe.FindStringSubmatch(entry.Name())
		if m == nil || m[1] != stamp {
			continue
		}
		seq, ok := parseBackupSeq(m[2])
		if !ok {
			continue
		}
		if seq+1 > next {
			next = seq + 1
		}
	}
	return next
}

// createOnceFileStrict creates path exclusively and reports os.ErrExist when
// the file is already present.
func createOnceFileStrict(path string, data []byte) error {
	return createExclusiveFile(path, data, 0o600)
}

type rotatingBackup struct {
	name  string
	stamp string
	seq   int
}

func pruneRotatingBackups(dir string, keep int) error {
	if err := winutil.CheckNoSymlinkAncestors(dir); err != nil {
		return fmt.Errorf("validate rotating backup directory %s: %w", dir, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read rotating backup directory %s: %w", dir, err)
	}
	return pruneCollectedBackups(dir, collectRotatingBackups(entries), keep)
}

func pruneCollectedBackups(dir string, found []rotatingBackup, keep int) error {
	if len(found) <= keep {
		return nil
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].stamp != found[j].stamp {
			return found[i].stamp < found[j].stamp
		}
		return found[i].seq < found[j].seq
	})
	var removeErrs []error
	for _, old := range found[:len(found)-keep] {
		full := filepath.Join(dir, old.name)
		if rp, err := winutil.IsReparsePoint(full); err != nil || rp {
			continue
		}
		if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
			removeErrs = append(removeErrs, err)
		}
	}
	if len(removeErrs) > 0 {
		return fmt.Errorf("prune rotating backups in %s: %w", dir, errors.Join(removeErrs...))
	}
	return nil
}

func collectRotatingBackups(entries []os.DirEntry) []rotatingBackup {
	found := make([]rotatingBackup, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		m := rotatingBackupRe.FindStringSubmatch(entry.Name())
		if m == nil {
			continue
		}
		seq, ok := parseBackupSeq(m[2])
		if !ok {
			continue
		}
		found = append(found, rotatingBackup{name: entry.Name(), stamp: m[1], seq: seq})
	}
	return found
}
