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
	if got := resolveSystemDir(func() (string, error) { return `E:\Win\System32`, nil }, `D:\Other`); got != `E:\Win\System32` {
		t.Fatalf("got %q", got)
	}
	if got := resolveSystemDir(func() (string, error) { return "", errors.New("fail") }, `D:\Win`); got != `D:\Win\System32` {
		t.Fatalf("fallback got %q", got)
	}
	if got := resolveSystemDir(func() (string, error) { return "", errors.New("fail") }, ""); got != `C:\Windows\System32` {
		t.Fatalf("default fallback got %q", got)
	}
	if got := windowsHostsPathFromDir(`C:\Win\System32`); got != `C:\Win\System32\drivers\etc\hosts` {
		t.Fatalf("hosts path got %q", got)
	}
	if got := ipconfigPathFromDir(`C:\Win\System32`); got != `C:\Win\System32\ipconfig.exe` {
		t.Fatalf("ipconfig path got %q", got)
	}
}

func TestIsSinkholeIP_Narrowed(t *testing.T) {
	t.Parallel()
	for _, yes := range []string{"0.0.0.0", "127.0.0.1", "::", "::1", "::ffff:0.0.0.0", "::ffff:127.0.0.1"} {
		if !isSinkholeIP(yes) {
			t.Errorf("expected %q to be sinkhole", yes)
		}
	}
	for _, no := range []string{"127.0.0.2", "127.1.2.3", "35.186.224.25", "not-an-ip"} {
		if isSinkholeIP(no) {
			t.Errorf("expected %q NOT to be sinkhole", no)
		}
	}
}

func TestReadOnlyChmodRestoreWarningAndRetryWindow(t *testing.T) {
	var total time.Duration
	for _, d := range replaceRetryDelays {
		total += d
	}
	if len(replaceRetryDelays) < 5 || total < 750*time.Millisecond {
		t.Fatalf("replaceRetryDelays = %v (total %v); want >=6 attempts (~800ms)", replaceRetryDelays, total)
	}

	origChmod := chmodRestoreFn
	origWarn := warnChmodRestore
	t.Cleanup(func() {
		chmodRestoreFn = origChmod
		warnChmodRestore = origWarn
	})

	var warnedPath string
	var warnedErr error
	chmodRestoreFn = func(string, os.FileMode) error { return errors.New("chmod blocked") }
	warnChmodRestore = func(p string, err error) { warnedPath, warnedErr = p, err }

	dir := t.TempDir()
	hp := filepath.Join(dir, "hosts")
	if err := os.WriteFile(hp, []byte("127.0.0.1 localhost\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(hp, 0o644) })
	if err := atomicWriteFile(hp, []byte("127.0.0.1 localhost\n# ok\n"), 0o644); err != nil {
		t.Fatalf("atomicWriteFile must succeed even if post-rename chmod restore fails: %v", err)
	}
	if runtime.GOOS == "windows" && (warnedPath != hp || warnedErr == nil) {
		t.Fatalf("expected non-fatal chmod restore warning for %q, got path=%q err=%v", hp, warnedPath, warnedErr)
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
		{Line: 4, IP: "35.186.224.25", Host: "open.spotify.com"},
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
	if !AlreadyMatchesManaged(hp, testSpotifyIP, []string{"open.spotify.com", "api.spotify.com"}, nil) {
		t.Fatal("expected AlreadyMatchesManaged true when only untouchable sinkhole sits above matching block")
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
	if AlreadyMatchesManaged(hp2, testSpotifyIP, []string{"open.spotify.com", "api.spotify.com"}, nil) {
		t.Fatal("expected AlreadyMatchesManaged false when non-sinkhole conflict exists outside block")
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
	if AlreadyMatchesManaged(hp, testSpotifyIP, []string{"open.spotify.com", "api.spotify.com"}, nil) {
		t.Fatal("mixed managed block must not match")
	}
}

func TestRemoveManagedWithResult_NoOpAndChange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		orig string
	}{
		{"clean with trailing newline", "127.0.0.1 localhost\n"},
		{"clean without trailing newline", "127.0.0.1 localhost"},
		{"clean with trailing blank lines", "127.0.0.1 localhost\n\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hp := writeTestHosts(t, tc.orig)
			bk := filepath.Join(t.TempDir(), "bk")
			changed, err := RemoveManagedWithResult(hp, bk, []string{"open.spotify.com"})
			if err != nil || changed {
				t.Fatalf("no-op RemoveManagedWithResult = (%v, %v); want (false, nil)", changed, err)
			}
			if _, err := os.Stat(bk); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("backup dir must not be created on no-op: %v", err)
			}
			got, _ := os.ReadFile(hp)
			if string(got) != tc.orig {
				t.Fatalf("clean hosts was rewritten: got %q; want %q", string(got), tc.orig)
			}
		})
	}

	withBlock := "127.0.0.1 localhost\n\n" + BeginMarker + "\n" + testSpotifyIP + " open.spotify.com\n" + EndMarker + "\n"
	hp2 := writeTestHosts(t, withBlock)
	bk2 := filepath.Join(t.TempDir(), "bk2")
	changed, err := RemoveManagedWithResult(hp2, bk2, []string{"open.spotify.com"})
	if err != nil || !changed {
		t.Fatalf("RemoveManagedWithResult = (%v, %v); want (true, nil)", changed, err)
	}
}

func TestUpdateWithOptions_PrunesStaleDomainsAndAdoptsUnmanaged(t *testing.T) {
	t.Parallel()
	// Extra stale domain inside managed block must trigger rewrite & prune (Core #3).
	stale := strings.Join([]string{
		"127.0.0.1 localhost",
		BeginMarker,
		testSpotifyIP + " open.spotify.com",
		testSpotifyIP + " api.spotify.com",
		testSpotifyIP + " misc.scdn.co",
		EndMarker,
		"",
	}, "\n")
	hp := writeTestHosts(t, stale)
	bk := filepath.Join(t.TempDir(), "bk")
	managed := []string{"open.spotify.com", "api.spotify.com", "misc.scdn.co"}
	if AlreadyMatchesManaged(hp, testSpotifyIP, []string{"open.spotify.com", "api.spotify.com"}, managed) {
		t.Fatal("AlreadyMatchesManaged must be false when block contains stale extra domain misc.scdn.co")
	}
	changed, err := UpdateWithOptions(hp, bk, testSpotifyIP, []string{"open.spotify.com", "api.spotify.com"}, managed, 5, false)
	if err != nil || !changed {
		t.Fatalf("UpdateWithOptions stale prune = (%v, %v); want (true, nil)", changed, err)
	}
	got, _ := os.ReadFile(hp)
	if strings.Contains(string(got), "misc.scdn.co") {
		t.Fatalf("stale misc.scdn.co was not pruned:\n%s", string(got))
	}

	// Unmanaged entries outside markers must be adopted into managed block (Core #3).
	unmanaged := "127.0.0.1 localhost\n" + testSpotifyIP + " open.spotify.com\n"
	hp2 := writeTestHosts(t, unmanaged)
	bk2 := filepath.Join(t.TempDir(), "bk2")
	if AlreadyMatchesManaged(hp2, testSpotifyIP, []string{"open.spotify.com"}, []string{"open.spotify.com"}) {
		t.Fatal("AlreadyMatchesManaged must be false when no managed block exists")
	}
	changed, err = UpdateWithOptions(hp2, bk2, testSpotifyIP, []string{"open.spotify.com"}, []string{"open.spotify.com"}, 5, false)
	if err != nil || !changed {
		t.Fatalf("UpdateWithOptions adopt unmanaged = (%v, %v); want (true, nil)", changed, err)
	}
	st, err := ReadStatus(hp2, "")
	if err != nil || !st.Active {
		t.Fatalf("ReadStatus after adopt = (%+v, %v); want Active=true", st, err)
	}
}

func TestReadStatus_DomainIPs(t *testing.T) {
	t.Parallel()
	const fallbackIP = "104.199.65.124"
	hp := writeTestHosts(t, strings.Join([]string{
		BeginMarker,
		testSpotifyIP + " API.spotify.com open.spotify.com",
		fallbackIP + " misc.scdn.co i.scdn.co",
		EndMarker,
		"",
	}, "\n"))
	st, err := ReadStatus(hp, "")
	if err != nil {
		t.Fatalf("ReadStatus: %v", err)
	}
	want := map[string]string{
		"api.spotify.com":  testSpotifyIP,
		"open.spotify.com": testSpotifyIP,
		"misc.scdn.co":     fallbackIP,
		"i.scdn.co":        fallbackIP,
	}
	if len(st.DomainIPs) != len(want) {
		t.Fatalf("DomainIPs = %v; want %v", st.DomainIPs, want)
	}
	for k, v := range want {
		if st.DomainIPs[k] != v {
			t.Errorf("DomainIPs[%q] = %q; want %q", k, st.DomainIPs[k], v)
		}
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

func TestEnsureBackups_EnforcesProtectedDirWhenElevated(t *testing.T) {
	t.Parallel()
	raw := []byte("127.0.0.1 localhost\n")

	t.Run("elevated protected subpath calls ensureDir before creating backups", func(t *testing.T) {
		t.Parallel()
		bk := filepath.Join(t.TempDir(), "prot")
		var ensured bool
		err := ensureBackupsWith(bk, raw,
			func() bool { return true },
			func(p string) bool { return p == bk },
			func(p string) error {
				ensured = p == bk
				return os.MkdirAll(p, 0o700)
			},
		)
		if err != nil {
			t.Fatalf("ensureBackupsWith: %v", err)
		}
		if !ensured {
			t.Fatal("expected ensureDir called for elevated protected backup dir")
		}
		for _, name := range []string{OrigBackupName, latestBackupName} {
			if _, err := os.Stat(filepath.Join(bk, name)); err != nil {
				t.Fatalf("expected %s created: %v", name, err)
			}
		}
	})

	t.Run("elevated protected subpath fails closed if ensureDir errors", func(t *testing.T) {
		t.Parallel()
		bk := filepath.Join(t.TempDir(), "prot-fail")
		boom := errors.New("untrusted owner")
		err := ensureBackupsWith(bk, raw,
			func() bool { return true },
			func(string) bool { return true },
			func(string) error { return boom },
		)
		if !errors.Is(err, boom) {
			t.Fatalf("got %v; want boom", err)
		}
		if _, statErr := os.Stat(filepath.Join(bk, OrigBackupName)); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("must not create backup after ensureDir failure: %v", statErr)
		}
	})

	t.Run("non-elevated or non-protected skips ensureDir", func(t *testing.T) {
		t.Parallel()
		bk := filepath.Join(t.TempDir(), "plain")
		err := ensureBackupsWith(bk, raw,
			func() bool { return false },
			func(string) bool { return true },
			func(string) error { t.Fatal("must not call ensureDir when not elevated"); return nil },
		)
		if err != nil {
			t.Fatalf("non-elevated ensureBackupsWith: %v", err)
		}
		bk2 := filepath.Join(t.TempDir(), "plain2")
		err = ensureBackupsWith(bk2, raw,
			func() bool { return true },
			func(string) bool { return false },
			func(string) error { t.Fatal("must not call ensureDir for non-protected dir"); return nil },
		)
		if err != nil {
			t.Fatalf("non-protected ensureBackupsWith: %v", err)
		}
	})
}
