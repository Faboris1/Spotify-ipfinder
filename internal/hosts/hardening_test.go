package hosts

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestResolveSystemDirAndPaths(t *testing.T) {
	t.Parallel()
	if got := resolveSystemDir(func() (string, bool) { return `E:\Win\System32`, true }, `D:\Other`); got != `E:\Win\System32` {
		t.Fatalf("got %q", got)
	}
	if got := resolveSystemDir(func() (string, bool) { return "", false }, `D:\Win`); got != filepath.Join(`D:\Win`, "System32") {
		t.Fatalf("fallback got %q", got)
	}
	if got := resolveSystemDir(func() (string, bool) { return "", false }, ""); got != filepath.Join(`C:\Windows`, "System32") {
		t.Fatalf("default fallback got %q", got)
	}
	if got := windowsHostsPathFromDir(`C:\Win\System32`); got != filepath.Join(`C:\Win\System32`, "drivers", "etc", "hosts") {
		t.Fatalf("hosts path got %q", got)
	}
	if got := ipconfigPathFromDir(`C:\Win\System32`); got != filepath.Join(`C:\Win\System32`, "ipconfig.exe") {
		t.Fatalf("ipconfig path got %q", got)
	}
}

func TestIsSinkholeIP_Narrowed(t *testing.T) {
	t.Parallel()
	for _, yes := range []string{"0.0.0.0", "127.0.0.1", "::", "::ffff:0.0.0.0", "::ffff:127.0.0.1"} {
		if !isSinkholeIP(yes) {
			t.Errorf("expected %q to be sinkhole", yes)
		}
	}
	for _, no := range []string{"127.0.0.2", "127.1.2.3", "::1", "35.186.224.25", "not-an-ip"} {
		if isSinkholeIP(no) {
			t.Errorf("expected %q NOT to be sinkhole", no)
		}
	}
}

func TestFindConflicts_MixedBlockAndSinkholeLoopback(t *testing.T) {
	t.Parallel()
	content := strings.Join([]string{
		"127.0.0.2 open.spotify.com",
		"127.0.0.1 open.spotify.com",
		BeginMarker,
		"35.186.224.25 open.spotify.com",
		"1.2.3.4 api.spotify.com accounts.spotify.com",
		EndMarker,
	}, "\n")
	hp := writeTestHosts(t, content)
	got, err := FindConflicts(hp, []string{"open.spotify.com", "api.spotify.com"})
	if err != nil {
		t.Fatal(err)
	}
	want := []Conflict{
		{Line: 1, IP: "127.0.0.2", Host: "open.spotify.com"},
		{Line: 2, IP: "127.0.0.1", Host: "open.spotify.com"},
		{Line: 5, IP: "1.2.3.4", Host: "api.spotify.com"},
		{Line: 5, IP: "1.2.3.4", Host: "accounts.spotify.com"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v; want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] got %+v; want %+v", i, got[i], want[i])
		}
	}
}

func TestAlreadyMatches_AndUpdate_SinkholeAboveBlockNoLoop(t *testing.T) {
	t.Parallel()
	content := strings.Join([]string{
		"0.0.0.0 open.spotify.com",
		BeginMarker,
		testSpotifyIP + " open.spotify.com",
		testSpotifyIP + " api.spotify.com",
		EndMarker,
		"",
	}, "\n")
	hp := writeTestHosts(t, content)
	bk := filepath.Join(t.TempDir(), "bk")
	if !AlreadyMatches(hp, testSpotifyIP, []string{"open.spotify.com", "api.spotify.com"}) {
		t.Fatal("expected AlreadyMatches true when only untouchable sinkhole sits above matching block")
	}
	changed, err := UpdateWithOptions(hp, bk, testSpotifyIP, []string{"open.spotify.com", "api.spotify.com"}, []string{"open.spotify.com", "api.spotify.com"}, 5, false)
	if err != nil || changed {
		t.Fatalf("UpdateWithOptions = (%v, %v); want (false, nil)", changed, err)
	}
	if _, err := os.Stat(bk); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backup dir must not be created on sinkhole no-loop skip: %v", err)
	}

	// Non-sinkhole conflict outside block forces rewrite.
	hp2 := writeTestHosts(t, "9.9.9.9 api.spotify.com\n"+content)
	if AlreadyMatches(hp2, testSpotifyIP, []string{"open.spotify.com", "api.spotify.com"}) {
		t.Fatal("expected AlreadyMatches false when non-sinkhole conflict exists outside block")
	}
	changed, err = UpdateWithOptions(hp2, bk, testSpotifyIP, []string{"open.spotify.com", "api.spotify.com"}, []string{"open.spotify.com", "api.spotify.com"}, 5, false)
	if err != nil || !changed {
		t.Fatalf("expected rewrite on non-sinkhole conflict, got (%v, %v)", changed, err)
	}
}

func TestAlreadyMatches_MixedBlockReturnsFalse(t *testing.T) {
	t.Parallel()
	content := strings.Join([]string{
		BeginMarker,
		testSpotifyIP + " open.spotify.com",
		"1.2.3.4 api.spotify.com",
		EndMarker,
	}, "\n")
	hp := writeTestHosts(t, content)
	if AlreadyMatches(hp, testSpotifyIP, []string{"open.spotify.com", "api.spotify.com"}) {
		t.Fatal("mixed managed block must not match")
	}
}

func TestRemoveManagedWithResult_NoOpAndChange(t *testing.T) {
	t.Parallel()
	orig := "127.0.0.1 localhost\n"
	hp := writeTestHosts(t, orig)
	bk := filepath.Join(t.TempDir(), "bk")
	changed, err := RemoveManagedWithResult(hp, bk, []string{"open.spotify.com"})
	if err != nil || changed {
		t.Fatalf("no-op RemoveManagedWithResult = (%v, %v); want (false, nil)", changed, err)
	}
	if _, err := os.Stat(bk); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backup dir must not be created on no-op: %v", err)
	}

	withBlock := "127.0.0.1 localhost\n\n" + BeginMarker + "\n" + testSpotifyIP + " open.spotify.com\n" + EndMarker + "\n"
	hp2 := writeTestHosts(t, withBlock)
	changed, err = RemoveManagedWithResult(hp2, bk, []string{"open.spotify.com"})
	if err != nil || !changed {
		t.Fatalf("RemoveManagedWithResult = (%v, %v); want (true, nil)", changed, err)
	}
}

func TestReadStatus_ShadowedMixedAndSymlinkBackup(t *testing.T) {
	t.Parallel()
	content := strings.Join([]string{
		"0.0.0.0 open.spotify.com",
		BeginMarker,
		testSpotifyIP + " open.spotify.com",
		"1.2.3.4 api.spotify.com",
		EndMarker,
	}, "\n")
	hp := writeTestHosts(t, content)
	st, err := ReadStatus(hp, "")
	if err != nil {
		t.Fatal(err)
	}
	if !st.Active || !st.Shadowed || !st.MixedIPs {
		t.Fatalf("status = %+v; want Active=true Shadowed=true MixedIPs=true", st)
	}
	if runtime.GOOS != "windows" {
		bk := t.TempDir()
		realFile := filepath.Join(bk, "real")
		_ = os.WriteFile(realFile, []byte("x"), 0600)
		link := filepath.Join(bk, OrigBackupName)
		if err := os.Symlink(realFile, link); err == nil {
			if regularFileExists(link) {
				t.Error("regularFileExists must reject symlink")
			}
		}
	}
}

func TestRestore_FailsWhenCurrentHostsUnreadable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	backup := filepath.Join(dir, OrigBackupName)
	if err := os.WriteFile(backup, []byte("127.0.0.1 localhost\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Make hosts an oversized regular file so readHostsFile fails during pre-restore backup.
	hp := filepath.Join(dir, "hosts")
	oversized := make([]byte, maxHostsBytes+1)
	if err := os.WriteFile(hp, oversized, 0644); err != nil {
		t.Fatal(err)
	}
	if err := Restore(hp, backup); err == nil {
		t.Fatal("Restore must fail when pre-restore readHostsFile fails")
	}
	// Confirm hosts was not overwritten.
	info, err := os.Stat(hp)
	if err != nil || info.Size() != maxHostsBytes+1 {
		t.Fatalf("hosts was modified on failed pre-restore backup: %v, size=%d", err, info.Size())
	}
}

func TestEnsureProtectedDir_Validation(t *testing.T) {
	t.Parallel()
	if err := EnsureProtectedDir(""); err == nil {
		t.Error("expected error for empty dir")
	}
	filePath := filepath.Join(t.TempDir(), "notadir")
	if err := os.WriteFile(filePath, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureProtectedDir(filePath); err == nil {
		t.Error("expected error when target is a regular file")
	}
	if runtime.GOOS != "windows" {
		dir := filepath.Join(t.TempDir(), "protected")
		if err := EnsureProtectedDir(dir); err != nil {
			t.Fatalf("EnsureProtectedDir: %v", err)
		}
		if ProtectedBackupDir() != "" {
			t.Errorf("ProtectedBackupDir on non-windows = %q; want empty", ProtectedBackupDir())
		}
	}
}

func TestParseBackupSeq_AndOverflow(t *testing.T) {
	t.Parallel()
	if n, ok := parseBackupSeq(""); !ok || n != 0 {
		t.Fatalf("empty = (%d, %v)", n, ok)
	}
	if n, ok := parseBackupSeq("42"); !ok || n != 42 {
		t.Fatalf("42 = (%d, %v)", n, ok)
	}
	if _, ok := parseBackupSeq("99999999999999999999999999999"); ok {
		t.Fatal("expected overflow rejection")
	}
	dir := t.TempDir()
	rot := filepath.Join(dir, RotatingBackupsDir)
	_ = os.MkdirAll(rot, 0700)
	_ = os.WriteFile(filepath.Join(rot, "hosts_2026-01-01_000000_99999999999999999999999999.bak"), []byte("x"), 0600)
	if err := writeRotatingBackup(dir, []byte("x"), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 5); err != nil {
		t.Fatalf("writeRotatingBackup with overflow filename: %v", err)
	}
	if err := pruneRotatingBackups(filepath.Join(t.TempDir(), "missing"), 3); err != nil {
		t.Fatalf("pruneRotatingBackups missing dir = %v; want nil", err)
	}
}
