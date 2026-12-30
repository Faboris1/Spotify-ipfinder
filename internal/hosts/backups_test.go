package hosts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func listDirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestWriteRotatingBackup_NameAndCollision(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	for i := 0; i < 3; i++ {
		if err := writeRotatingBackup(dir, []byte("data"), now, 20); err != nil {
			t.Fatalf("writeRotatingBackup #%d: %v", i, err)
		}
	}
	got := listDirNames(t, filepath.Join(dir, RotatingBackupsDir))
	want := []string{"hosts_2026-03-04_050607.bak", "hosts_2026-03-04_050607_1.bak", "hosts_2026-03-04_050607_2.bak"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("names = %v; want %v", got, want)
	}
	data, err := os.ReadFile(filepath.Join(dir, RotatingBackupsDir, want[0]))
	if err != nil || string(data) != "data" {
		t.Fatalf("backup content = %q, %v", data, err)
	}
}

func TestWriteRotatingBackup_PrunesOnlyMatching(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rot := filepath.Join(dir, RotatingBackupsDir)
	if err := os.MkdirAll(rot, 0700); err != nil {
		t.Fatal(err)
	}
	protected := []string{"hosts.orig.backup", "hosts.backup", "hosts_before_restore_20260101.bak", "notes.txt", "hosts_2026-01-01_000000.bak.keep"}
	for _, name := range protected {
		for _, d := range []string{dir, rot} {
			if err := os.WriteFile(filepath.Join(d, name), []byte("x"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Mkdir(filepath.Join(rot, "hosts_2026-01-01_000001.bak"), 0700); err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		if err := writeRotatingBackup(dir, []byte("x"), base.Add(time.Duration(i)*time.Second), 3); err != nil {
			t.Fatal(err)
		}
	}
	// Same-second collisions: _10 must sort after _2.
	for i := 0; i < 12; i++ {
		if err := writeRotatingBackup(dir, []byte("x"), base.Add(time.Hour), 3); err != nil {
			t.Fatal(err)
		}
	}

	got := listDirNames(t, rot)
	wantRotating := map[string]bool{
		"hosts_2026-01-01_010000_9.bak":  true,
		"hosts_2026-01-01_010000_10.bak": true,
		"hosts_2026-01-01_010000_11.bak": true,
	}
	count := 0
	for _, name := range got {
		if rotatingBackupRe.MatchString(name) {
			if info, _ := os.Lstat(filepath.Join(rot, name)); info != nil && info.IsDir() {
				continue
			}
			count++
			if !wantRotating[name] {
				t.Errorf("unexpected surviving rotating backup %s", name)
			}
		}
	}
	if count != 3 {
		t.Fatalf("surviving rotating backups = %d; want 3 (%v)", count, got)
	}
	for _, name := range protected {
		for _, d := range []string{dir, rot} {
			if _, err := os.Stat(filepath.Join(d, name)); err != nil {
				t.Errorf("protected file %s in %s was touched: %v", name, d, err)
			}
		}
	}
}

func TestWriteRotatingBackup_KeepDefaultsToTwenty(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 25; i++ {
		if err := writeRotatingBackup(dir, []byte("x"), base.Add(time.Duration(i)*time.Second), 0); err != nil {
			t.Fatal(err)
		}
	}
	got := listDirNames(t, filepath.Join(dir, RotatingBackupsDir))
	if len(got) != 20 {
		t.Fatalf("kept %d backups; want 20", len(got))
	}
	if got[0] != "hosts_2026-01-01_000005.bak" {
		t.Errorf("oldest kept = %s; want 000005", got[0])
	}
}

func TestWriteRotatingBackup_Errors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	// backupDir is a regular file: cannot create backups/ beneath it.
	if err := writeRotatingBackup(blocker, []byte("x"), time.Now(), 5); err == nil {
		t.Fatal("expected error when backup dir is a file")
	}

	// Writing into a missing directory fails with a non-collision error.
	dir2 := t.TempDir()
	if err := createUniqueBackup(filepath.Join(dir2, "missing"), "stamp", []byte("x")); err == nil {
		t.Fatal("expected error writing into a missing directory")
	}
}

func TestPruneRotatingBackups_MissingDirIsNoop(t *testing.T) {
	t.Parallel()
	pruneRotatingBackups(filepath.Join(t.TempDir(), "nope"), 3)
}

func TestCreateOnceFileStrict(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "a.bak")
	if err := createOnceFileStrict(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := createOnceFileStrict(path, []byte("two")); !os.IsExist(err) {
		t.Fatalf("second create error = %v; want exist", err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "one" {
		t.Fatalf("content = %q", data)
	}
}
