package hosts

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"
)

const (
	// RotatingBackupsDir is the subdirectory of the backup directory that holds
	// timestamped rotating hosts backups.
	RotatingBackupsDir = "backups"

	defaultKeepBackups   = 20
	rotatingTimeLayout   = "2006-01-02_150405"
	maxRotatingCollision = 10000
)

var rotatingBackupRe = regexp.MustCompile(`^hosts_(\d{4}-\d{2}-\d{2}_\d{6})(?:_(\d+))?\.bak$`)

// writeRotatingBackup stores raw as backups/hosts_YYYY-MM-DD_HHMMSS.bak inside
// backupDir (adding a _N suffix on same-second collisions) and prunes only
// matching rotating backups beyond the newest keep files (keep < 1 means 20).
func writeRotatingBackup(backupDir string, raw []byte, now time.Time, keep int) error {
	if keep < 1 {
		keep = defaultKeepBackups
	}
	dir := filepath.Join(backupDir, RotatingBackupsDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create rotating backup directory %s: %w", dir, err)
	}
	stamp := now.Format(rotatingTimeLayout)
	if err := createUniqueBackup(dir, stamp, raw); err != nil {
		return err
	}
	pruneRotatingBackups(dir, keep)
	return nil
}

func createUniqueBackup(dir, stamp string, raw []byte) error {
	for n := nextBackupSeq(dir, stamp); n < maxRotatingCollision; n++ {
		name := "hosts_" + stamp + ".bak"
		if n > 0 {
			name = "hosts_" + stamp + "_" + strconv.Itoa(n) + ".bak"
		}
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); err == nil {
			continue
		}
		err := createOnceFileStrict(path, raw)
		if err == nil {
			return nil
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("write rotating backup %s: %w", path, err)
		}
	}
	return fmt.Errorf("write rotating backup in %s: too many collisions", dir)
}

// nextBackupSeq returns the first unused sequence for stamp, always greater than
// any existing one so a pruned base name never makes a newer backup look older.
func nextBackupSeq(dir, stamp string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	next := 0
	for _, entry := range entries {
		m := rotatingBackupRe.FindStringSubmatch(entry.Name())
		if m == nil || m[1] != stamp {
			continue
		}
		seq := 0
		if m[2] != "" {
			seq, _ = strconv.Atoi(m[2])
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
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

type rotatingBackup struct {
	name  string
	stamp string
	seq   int
}

func pruneRotatingBackups(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	found := make([]rotatingBackup, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		m := rotatingBackupRe.FindStringSubmatch(entry.Name())
		if m == nil {
			continue
		}
		seq := 0
		if m[2] != "" {
			seq, _ = strconv.Atoi(m[2])
		}
		found = append(found, rotatingBackup{name: entry.Name(), stamp: m[1], seq: seq})
	}
	if len(found) <= keep {
		return
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].stamp != found[j].stamp {
			return found[i].stamp < found[j].stamp
		}
		return found[i].seq < found[j].seq
	})
	for _, old := range found[:len(found)-keep] {
		_ = os.Remove(filepath.Join(dir, old.name))
	}
}
