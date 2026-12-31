package hosts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var testManagedHosts = []string{
	"spotify.com",
	"www.spotify.com",
	"api.spotify.com",
	"open.spotify.com",
	"i.scdn.co",
	"scdn.co",
}

func TestUpdate_PreservesUserAndAdblockEntries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	hostsPath := filepath.Join(tmpDir, "hosts")
	backupDir := filepath.Join(tmpDir, "backups")

	initial := strings.Join([]string{
		"# My custom hosts file",
		"127.0.0.1 localhost",
		"::1 localhost",
		"192.168.1.50 docker.local # docker dev",
		"149.154.167.99 core.telegram.org",
		"140.82.121.4 github.com",
		"162.159.135.42 discord.com",
		"0.0.0.0 spotify.com # adblock sinkhole",
		"127.0.0.1 api.spotify.com # local stub",
		":: www.spotify.com # ipv6 sinkhole",
		"104.199.65.124 open.spotify.com # old proxy",
		"104.199.65.124 SPOTIFY.COM # uppercase old proxy",
		"104.199.65.124 i.scdn.co",
		"",
	}, "\r\n")

	if err := os.WriteFile(hostsPath, []byte(initial), 0644); err != nil {
		t.Fatalf("write initial hosts: %v", err)
	}

	passed := []string{"spotify.com", "open.spotify.com", "api.spotify.com"}
	if err := Update(hostsPath, backupDir, "185.233.200.10", passed, testManagedHosts); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	gotBytes, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatalf("read updated hosts: %v", err)
	}
	got := string(gotBytes)

	// Must preserve CRLF line endings
	if !strings.Contains(got, "\r\n") {
		t.Error("expected CRLF line endings to be preserved")
	}

	// Must preserve user & adblock lines
	mustContain := []string{
		"# My custom hosts file",
		"127.0.0.1 localhost",
		"::1 localhost",
		"192.168.1.50 docker.local # docker dev",
		"149.154.167.99 core.telegram.org",
		"140.82.121.4 github.com",
		"162.159.135.42 discord.com",
		"0.0.0.0 spotify.com # adblock sinkhole",
		"127.0.0.1 api.spotify.com # local stub",
		":: www.spotify.com # ipv6 sinkhole",
		BeginMarker,
		"185.233.200.10 spotify.com",
		"185.233.200.10 open.spotify.com",
		"185.233.200.10 api.spotify.com",
		EndMarker,
	}
	for _, want := range mustContain {
		if !strings.Contains(got, want) {
			t.Errorf("updated hosts missing %q\nfull output:\n%s", want, got)
		}
	}

	// Old non-adblock managed entries must be removed
	mustNotContain := []string{
		"104.199.65.124 open.spotify.com",
		"104.199.65.124 SPOTIFY.COM",
		"104.199.65.124 i.scdn.co",
	}
	for _, forbidden := range mustNotContain {
		if strings.Contains(got, forbidden) {
			t.Errorf("updated hosts should not contain %q\nfull output:\n%s", forbidden, got)
		}
	}

	// Verify both backups created
	origBackup, err := os.ReadFile(filepath.Join(backupDir, "hosts.orig.backup"))
	if err != nil {
		t.Fatalf("read hosts.orig.backup: %v", err)
	}
	if string(origBackup) != initial {
		t.Error("hosts.orig.backup does not match initial hosts")
	}

	latestBackup, err := os.ReadFile(filepath.Join(backupDir, "hosts.backup"))
	if err != nil {
		t.Fatalf("read hosts.backup: %v", err)
	}
	if string(latestBackup) != initial {
		t.Error("hosts.backup does not match initial hosts")
	}

	// Second update: orig backup MUST stay unchanged, latest backup MUST reflect first update
	firstUpdated := got
	if err := Update(hostsPath, backupDir, "37.221.93.128", []string{"spotify.com"}, testManagedHosts); err != nil {
		t.Fatalf("second Update failed: %v", err)
	}

	origAfter, err := os.ReadFile(filepath.Join(backupDir, "hosts.orig.backup"))
	if err != nil {
		t.Fatalf("read hosts.orig.backup after second update: %v", err)
	}
	if string(origAfter) != initial {
		t.Error("hosts.orig.backup was overwritten on second update")
	}

	latestAfter, err := os.ReadFile(filepath.Join(backupDir, "hosts.backup"))
	if err != nil {
		t.Fatalf("read hosts.backup after second update: %v", err)
	}
	if string(latestAfter) != firstUpdated {
		t.Error("hosts.backup was not updated to previous state on second update")
	}

	gotSecondBytes, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatalf("read hosts after second update: %v", err)
	}
	gotSecond := string(gotSecondBytes)
	if strings.Count(gotSecond, BeginMarker) != 1 || strings.Count(gotSecond, EndMarker) != 1 {
		t.Errorf("expected exactly 1 managed block, got:\n%s", gotSecond)
	}
	if strings.Contains(gotSecond, "185.233.200.10") {
		t.Errorf("expected old managed IP to be replaced, got:\n%s", gotSecond)
	}
	if !strings.Contains(gotSecond, "37.221.93.128 spotify.com") {
		t.Errorf("expected new managed IP entry, got:\n%s", gotSecond)
	}
}

func TestUpdate_MixedHostLinePreservesUnmanaged(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	hostsPath := filepath.Join(tmpDir, "hosts")
	backupDir := filepath.Join(tmpDir, "backups")

	initial := "10.0.0.50 spotify.com mycustom.local # keep comment\n"
	if err := os.WriteFile(hostsPath, []byte(initial), 0644); err != nil {
		t.Fatalf("write hosts: %v", err)
	}

	if err := Update(hostsPath, backupDir, "185.233.200.10", []string{"open.spotify.com"}, testManagedHosts); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	gotBytes, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatalf("read hosts: %v", err)
	}
	got := string(gotBytes)
	if !strings.Contains(got, "mycustom.local") {
		t.Errorf("expected unmanaged hostname to be preserved, got:\n%s", got)
	}
	if !strings.Contains(got, "# keep comment") {
		t.Errorf("expected inline comment to be preserved, got:\n%s", got)
	}
	if strings.Contains(got, "10.0.0.50 spotify.com") {
		t.Errorf("expected managed hostname to be removed from mixed line, got:\n%s", got)
	}
}

func TestUpdate_NoTrailingNewlineAndLF(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	hostsPath := filepath.Join(tmpDir, "hosts")
	backupDir := filepath.Join(tmpDir, "backups")

	initial := "127.0.0.1 localhost\n140.82.121.4 github.com"
	if err := os.WriteFile(hostsPath, []byte(initial), 0644); err != nil {
		t.Fatalf("write hosts: %v", err)
	}

	if err := Update(hostsPath, backupDir, "185.233.200.10", []string{"spotify.com"}, testManagedHosts); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	gotBytes, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatalf("read hosts: %v", err)
	}
	got := string(gotBytes)
	if strings.Contains(got, "github.com"+BeginMarker) {
		t.Errorf("marker concatenated onto previous line without newline:\n%s", got)
	}
	if !strings.Contains(got, "140.82.121.4 github.com") {
		t.Errorf("github.com missing:\n%s", got)
	}
	if !strings.HasSuffix(got, "\n") {
		t.Errorf("expected trailing newline at EOF:\n%q", got)
	}
}

func TestUpdate_HandlesNestedAndUnclosedMarkers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		initial        string
		mustContain    []string
		mustNotContain []string
	}{
		{
			name: "nested markers",
			initial: strings.Join([]string{
				"127.0.0.1 localhost",
				BeginMarker,
				"1.1.1.1 spotify.com",
				BeginMarker,
				"2.2.2.2 open.spotify.com",
				EndMarker,
				"3.3.3.3 api.spotify.com",
				EndMarker,
				"140.82.121.4 github.com",
				"",
			}, "\n"),
			mustContain:    []string{"127.0.0.1 localhost", "140.82.121.4 github.com", "185.233.200.10 spotify.com"},
			mustNotContain: []string{"1.1.1.1 spotify.com", "2.2.2.2 open.spotify.com", "3.3.3.3 api.spotify.com"},
		},
		{
			name: "unclosed begin marker preserves user lines below",
			initial: strings.Join([]string{
				"127.0.0.1 localhost",
				BeginMarker,
				"4.4.4.4 spotify.com",
				"140.82.121.4 github.com",
				"",
			}, "\n"),
			mustContain:    []string{"127.0.0.1 localhost", "140.82.121.4 github.com", "185.233.200.10 spotify.com"},
			mustNotContain: []string{"4.4.4.4 spotify.com"},
		},
		{
			name: "duplicate begin single end preserves user lines after end",
			initial: strings.Join([]string{
				"127.0.0.1 localhost",
				BeginMarker,
				"5.5.5.5 spotify.com",
				BeginMarker,
				"6.6.6.6 open.spotify.com",
				EndMarker,
				"140.82.121.4 github.com",
				"",
			}, "\n"),
			mustContain:    []string{"127.0.0.1 localhost", "140.82.121.4 github.com", "185.233.200.10 spotify.com"},
			mustNotContain: []string{"5.5.5.5 spotify.com", "6.6.6.6 open.spotify.com"},
		},
		{
			name: "orphan end marker dropped",
			initial: strings.Join([]string{
				"127.0.0.1 localhost",
				EndMarker,
				"140.82.121.4 github.com",
				"",
			}, "\n"),
			mustContain: []string{"127.0.0.1 localhost", "140.82.121.4 github.com", "185.233.200.10 spotify.com"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tmpDir := t.TempDir()
			hostsPath := filepath.Join(tmpDir, "hosts")
			backupDir := filepath.Join(tmpDir, "backups")
			if err := os.WriteFile(hostsPath, []byte(tt.initial), 0644); err != nil {
				t.Fatalf("write hosts: %v", err)
			}

			if err := Update(hostsPath, backupDir, "185.233.200.10", []string{"spotify.com"}, testManagedHosts); err != nil {
				t.Fatalf("Update failed: %v", err)
			}

			gotBytes, err := os.ReadFile(hostsPath)
			if err != nil {
				t.Fatalf("read hosts: %v", err)
			}
			got := string(gotBytes)

			if strings.Count(got, BeginMarker) != 1 || strings.Count(got, EndMarker) != 1 {
				t.Errorf("expected exactly 1 BEGIN and 1 END marker, got:\n%s", got)
			}
			for _, want := range tt.mustContain {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q in:\n%s", want, got)
				}
			}
			for _, forbidden := range tt.mustNotContain {
				if strings.Contains(got, forbidden) {
					t.Errorf("unexpected %q in:\n%s", forbidden, got)
				}
			}
		})
	}
}

func TestUpdate_ValidationErrors(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	hostsPath := filepath.Join(tmpDir, "hosts")
	backupDir := filepath.Join(tmpDir, "backups")
	original := "127.0.0.1 localhost\n"
	if err := os.WriteFile(hostsPath, []byte(original), 0644); err != nil {
		t.Fatalf("write hosts: %v", err)
	}

	tests := []struct {
		name    string
		ip      string
		domains []string
	}{
		{name: "empty ip", ip: "", domains: []string{"spotify.com"}},
		{name: "invalid ip", ip: "not-an-ip", domains: []string{"spotify.com"}},
		{name: "ipv6 rejected", ip: "2001:db8::1", domains: []string{"spotify.com"}},
		{name: "ipv4-mapped ipv6 rejected", ip: "::ffff:1.2.3.4", domains: []string{"spotify.com"}},
		{name: "ip with newline", ip: "185.233.200.10\n1.2.3.4 evil.com", domains: []string{"spotify.com"}},
		{name: "unspecified ip rejected", ip: "0.0.0.0", domains: []string{"spotify.com"}},
		{name: "loopback ip rejected", ip: "127.0.0.1", domains: []string{"spotify.com"}},
		{name: "private ip rejected", ip: "192.168.1.1", domains: []string{"spotify.com"}},
		{name: "rfc1918 10.x ip rejected", ip: "10.0.0.1", domains: []string{"spotify.com"}},
		{name: "test-net ip rejected", ip: "198.51.100.1", domains: []string{"spotify.com"}},
		{name: "empty domains slice", ip: "185.233.200.10", domains: nil},
		{name: "empty domain entry", ip: "185.233.200.10", domains: []string{""}},
		{name: "domain with whitespace", ip: "185.233.200.10", domains: []string{"spotify.com evil.com"}},
		{name: "domain with newline", ip: "185.233.200.10", domains: []string{"spotify.com\n1.2.3.4 evil.com"}},
		{name: "domain with control char", ip: "185.233.200.10", domains: []string{"spotify.com\x00"}},
		{name: "domain with invalid char", ip: "185.233.200.10", domains: []string{"spotify$.com"}},
		{name: "domain leading dot", ip: "185.233.200.10", domains: []string{".spotify.com"}},
		{name: "domain trailing dot", ip: "185.233.200.10", domains: []string{"spotify.com."}},
		{name: "domain label starts with hyphen", ip: "185.233.200.10", domains: []string{"-spotify.com"}},
		{name: "domain label ends with hyphen", ip: "185.233.200.10", domains: []string{"foo-.com"}},
		{name: "domain empty label", ip: "185.233.200.10", domains: []string{"a..b.com"}},
		{name: "domain exceeds 253 chars", ip: "185.233.200.10", domains: []string{strings.Repeat("a.", 126) + "ab"}},
		{name: "domain label too long", ip: "185.233.200.10", domains: []string{strings.Repeat("a", 64) + ".com"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := Update(hostsPath, backupDir, tt.ip, tt.domains, testManagedHosts); err == nil {
				t.Errorf("expected error for ip=%q domains=%v, got nil", tt.ip, tt.domains)
			}
		})
	}

	after, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatalf("read hosts: %v", err)
	}
	if string(after) != original {
		t.Errorf("hostsPath modified after validation errors: got %q want %q", string(after), original)
	}
	if _, err := os.Stat(backupDir); !os.IsNotExist(err) {
		t.Errorf("backupDir should not be created on validation errors, stat err=%v", err)
	}
}

func TestUpdate_FailsWhenHostsUnreadableOrBackupFails(t *testing.T) {
	t.Parallel()

	t.Run("missing hosts file aborts without creating it", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "missing-hosts")
		backupDir := filepath.Join(tmpDir, "backups")

		if err := Update(hostsPath, backupDir, "185.233.200.10", []string{"spotify.com"}, testManagedHosts); err == nil {
			t.Fatal("expected error for missing hosts file")
		}
		if _, err := os.Stat(hostsPath); !os.IsNotExist(err) {
			t.Errorf("missing hosts file must not be created, stat err=%v", err)
		}
	})

	t.Run("backupDir is a regular file aborts without modifying hosts", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		backupDir := filepath.Join(tmpDir, "not-a-dir")

		original := "127.0.0.1 localhost\n"
		if err := os.WriteFile(hostsPath, []byte(original), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}
		if err := os.WriteFile(backupDir, []byte("blocker"), 0644); err != nil {
			t.Fatalf("write blocker file: %v", err)
		}

		if err := Update(hostsPath, backupDir, "185.233.200.10", []string{"spotify.com"}, testManagedHosts); err == nil {
			t.Fatal("expected error when backupDir is invalid")
		}
		after, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatalf("read hosts: %v", err)
		}
		if string(after) != original {
			t.Errorf("hosts modified despite backup failure: %q", string(after))
		}
	})
}

func TestRemoveManaged(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	hostsPath := filepath.Join(tmpDir, "hosts")
	backupDir := filepath.Join(tmpDir, "backups")

	initial := strings.Join([]string{
		"127.0.0.1 localhost",
		"0.0.0.0 spotify.com # adblock",
		"104.199.65.124 open.spotify.com # stray managed",
		"140.82.121.4 github.com",
		BeginMarker,
		"185.233.200.10 spotify.com",
		"185.233.200.10 api.spotify.com",
		EndMarker,
		"",
	}, "\n")
	if err := os.WriteFile(hostsPath, []byte(initial), 0644); err != nil {
		t.Fatalf("write hosts: %v", err)
	}

	if err := RemoveManaged(hostsPath, backupDir, testManagedHosts); err != nil {
		t.Fatalf("RemoveManaged failed: %v", err)
	}

	gotBytes, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatalf("read hosts: %v", err)
	}
	got := string(gotBytes)

	for _, want := range []string{"127.0.0.1 localhost", "0.0.0.0 spotify.com # adblock", "140.82.121.4 github.com"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing preserved line %q in:\n%s", want, got)
		}
	}
	for _, forbidden := range []string{BeginMarker, EndMarker, "185.233.200.10", "104.199.65.124"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("unexpected %q after RemoveManaged:\n%s", forbidden, got)
		}
	}

	if _, err := os.Stat(filepath.Join(backupDir, "hosts.orig.backup")); err != nil {
		t.Errorf("expected hosts.orig.backup to exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(backupDir, "hosts.backup")); err != nil {
		t.Errorf("expected hosts.backup to exist: %v", err)
	}
}

func TestRestore(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	hostsPath := filepath.Join(tmpDir, "hosts")
	backupPath := filepath.Join(tmpDir, "hosts.orig.backup")

	backupContent := "127.0.0.1 localhost\n140.82.121.4 github.com\n"
	if err := os.WriteFile(hostsPath, []byte("corrupted"), 0644); err != nil {
		t.Fatalf("write hosts: %v", err)
	}
	if err := os.WriteFile(backupPath, []byte(backupContent), 0644); err != nil {
		t.Fatalf("write backup: %v", err)
	}

	if err := Restore(hostsPath, backupPath); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	gotBytes, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatalf("read hosts: %v", err)
	}
	if string(gotBytes) != backupContent {
		t.Errorf("restored content mismatch: got %q want %q", string(gotBytes), backupContent)
	}
	prevBytes, err := os.ReadFile(filepath.Join(tmpDir, latestBackupName))
	if err != nil {
		t.Fatalf("expected hosts.backup to be saved before restore: %v", err)
	}
	if string(prevBytes) != "corrupted" {
		t.Errorf("hosts.backup mismatch: got %q want %q", string(prevBytes), "corrupted")
	}

	t.Run("missing backup fails", func(t *testing.T) {
		t.Parallel()
		if err := Restore(hostsPath, filepath.Join(tmpDir, "nope.backup")); err == nil {
			t.Error("expected error for missing backup")
		}
	})

	t.Run("empty backup fails", func(t *testing.T) {
		t.Parallel()
		emptyPath := filepath.Join(tmpDir, "empty.backup")
		if err := os.WriteFile(emptyPath, nil, 0644); err != nil {
			t.Fatalf("write empty backup: %v", err)
		}
		if err := Restore(hostsPath, emptyPath); err == nil {
			t.Error("expected error for empty backup")
		}
	})

	t.Run("whitespace-only backup fails", func(t *testing.T) {
		t.Parallel()
		wsPath := filepath.Join(tmpDir, "ws.backup")
		if err := os.WriteFile(wsPath, []byte("\xef\xbb\xbf  \t\r\n  "), 0644); err != nil {
			t.Fatalf("write ws backup: %v", err)
		}
		if err := Restore(hostsPath, wsPath); err == nil {
			t.Error("expected error for whitespace-only backup")
		}
	})

	t.Run("binary NUL backup fails", func(t *testing.T) {
		t.Parallel()
		binPath := filepath.Join(tmpDir, "bin.backup")
		if err := os.WriteFile(binPath, []byte("127.0.0.1 localhost\x00evil\n"), 0644); err != nil {
			t.Fatalf("write bin backup: %v", err)
		}
		if err := Restore(hostsPath, binPath); err == nil {
			t.Error("expected error for NUL/binary backup")
		}
	})

	t.Run("oversized backup fails", func(t *testing.T) {
		t.Parallel()
		hugePath := filepath.Join(tmpDir, "huge.backup")
		f, err := os.Create(hugePath)
		if err != nil {
			t.Fatalf("create huge backup: %v", err)
		}
		if err := f.Truncate(maxHostsBytes + 1); err != nil {
			_ = f.Close()
			t.Fatalf("truncate huge backup: %v", err)
		}
		_ = f.Close()
		if err := Restore(hostsPath, hugePath); err == nil {
			t.Error("expected error for oversized backup")
		}
	})

	t.Run("target missing writes with 0644", func(t *testing.T) {
		t.Parallel()
		subDir := t.TempDir()
		missingTarget := filepath.Join(subDir, "hosts")
		srcBackup := filepath.Join(subDir, OrigBackupName)
		if err := os.WriteFile(srcBackup, []byte("127.0.0.1 localhost\n"), 0644); err != nil {
			t.Fatalf("write backup: %v", err)
		}
		if err := Restore(missingTarget, srcBackup); err != nil {
			t.Fatalf("Restore to missing target failed: %v", err)
		}
		info, err := os.Stat(missingTarget)
		if err != nil {
			t.Fatalf("stat restored target: %v", err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0644 {
			t.Errorf("restored perm = %o; want 0644", info.Mode().Perm())
		}
		if _, err := os.Stat(filepath.Join(subDir, latestBackupName)); !os.IsNotExist(err) {
			t.Errorf("hosts.backup must not be created when target did not exist")
		}
	})

	t.Run("directory target fails", func(t *testing.T) {
		t.Parallel()
		subDir := t.TempDir()
		dirTarget := filepath.Join(subDir, "hosts-dir")
		if err := os.Mkdir(dirTarget, 0755); err != nil {
			t.Fatalf("mkdir target: %v", err)
		}
		if err := Restore(dirTarget, backupPath); err == nil {
			t.Error("expected error when target is directory")
		}
	})
}

func TestDefaultHostsPath(t *testing.T) {
	t.Parallel()
	if DefaultHostsPath == "" {
		t.Fatal("DefaultHostsPath must not be empty")
	}
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(DefaultHostsPath), `\system32\drivers\etc\hosts`) {
		t.Errorf("unexpected Windows DefaultHostsPath: %q", DefaultHostsPath)
	}
}

func TestFlushDNS_CancelledContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := FlushDNS(ctx)
	if runtime.GOOS == "windows" && err == nil {
		t.Error("expected error for cancelled context on Windows")
	}
}

func TestVerifyPreserved_DetectsDroppedLine(t *testing.T) {
	t.Parallel()
	expected := []string{"127.0.0.1 localhost", "140.82.121.4 github.com"}
	output := []string{"127.0.0.1 localhost"}
	if err := verifyPreserved(expected, output); err == nil {
		t.Fatal("expected sanity check error when a preserved line is missing")
	}
}

func TestRemoveManaged_Errors(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	if err := RemoveManaged(filepath.Join(tmpDir, "missing"), filepath.Join(tmpDir, "backups"), testManagedHosts); err == nil {
		t.Error("expected error for missing hosts file")
	}

	hostsPath := filepath.Join(tmpDir, "hosts")
	if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\n"), 0644); err != nil {
		t.Fatalf("write hosts: %v", err)
	}
	if err := RemoveManaged(hostsPath, "", testManagedHosts); err == nil {
		t.Error("expected error for empty backupDir")
	}
}

func TestUpdate_DuplicateDomainsAndReadOnlyTarget(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	hostsPath := filepath.Join(tmpDir, "hosts")
	backupDir := filepath.Join(tmpDir, "backups")

	if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\n"), 0444); err != nil {
		t.Fatalf("write read-only hosts: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(hostsPath, 0644) })

	if err := Update(hostsPath, backupDir, "185.233.200.10", []string{"Spotify.COM", "spotify.com"}, nil); err != nil {
		t.Fatalf("Update failed on read-only target: %v", err)
	}

	gotBytes, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatalf("read hosts: %v", err)
	}
	got := string(gotBytes)
	if strings.Count(got, "185.233.200.10 spotify.com") != 1 {
		t.Errorf("expected deduplicated lowercase domain entry, got:\n%s", got)
	}
	if runtime.GOOS == "windows" {
		info, err := os.Stat(hostsPath)
		if err != nil {
			t.Fatalf("stat updated hosts: %v", err)
		}
		if info.Mode().Perm()&0200 != 0 {
			t.Errorf("expected read-only flag to be restored on Windows, got perm=%o", info.Mode().Perm())
		}
	}
}

func TestUpdate_BOMAndCROnlyAndMappedIPv6SinkholeAndMismatchedMarkers(t *testing.T) {
	t.Parallel()

	t.Run("UTF-8 BOM preserves BEGIN marker matching and adblock line", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		backupDir := filepath.Join(tmpDir, "backups")
		initial := utf8BOM + strings.Join([]string{
			BeginMarker,
			"104.199.65.124 spotify.com",
			EndMarker,
			"0.0.0.0 api.spotify.com # adblock",
			"127.0.0.1 localhost",
			"",
		}, "\n")
		if err := os.WriteFile(hostsPath, []byte(initial), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}
		if err := Update(hostsPath, backupDir, "185.233.200.10", []string{"spotify.com"}, testManagedHosts); err != nil {
			t.Fatalf("Update failed: %v", err)
		}
		outBytes, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatalf("read hosts: %v", err)
		}
		out := string(outBytes)
		if !strings.HasPrefix(out, utf8BOM) {
			t.Errorf("expected UTF-8 BOM to be preserved")
		}
		if strings.Count(out, BeginMarker) != 1 || strings.Count(out, EndMarker) != 1 {
			t.Errorf("expected single managed block, got:\n%s", out)
		}
		if strings.Contains(out, "104.199.65.124") {
			t.Errorf("old managed IP should be removed:\n%s", out)
		}
		if !strings.Contains(out, "0.0.0.0 api.spotify.com # adblock") {
			t.Errorf("adblock line lost:\n%s", out)
		}
	})

	t.Run("UTF-8 BOM on line 1 adblock entry is preserved", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		backupDir := filepath.Join(tmpDir, "backups")
		initial := utf8BOM + "0.0.0.0 spotify.com # adblock line 1\n127.0.0.1 localhost\n"
		if err := os.WriteFile(hostsPath, []byte(initial), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}
		if err := Update(hostsPath, backupDir, "185.233.200.10", []string{"spotify.com"}, testManagedHosts); err != nil {
			t.Fatalf("Update failed: %v", err)
		}
		outBytes, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatalf("read hosts: %v", err)
		}
		if !strings.Contains(string(outBytes), "0.0.0.0 spotify.com # adblock line 1") {
			t.Errorf("line 1 BOM adblock entry lost:\n%s", string(outBytes))
		}
	})

	t.Run("CR-only line endings are split properly", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		backupDir := filepath.Join(tmpDir, "backups")
		initial := "127.0.0.1 localhost\r104.199.65.124 spotify.com\r140.82.121.4 github.com\r"
		if err := os.WriteFile(hostsPath, []byte(initial), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}
		if err := Update(hostsPath, backupDir, "185.233.200.10", []string{"spotify.com"}, testManagedHosts); err != nil {
			t.Fatalf("Update failed: %v", err)
		}
		outBytes, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatalf("read hosts: %v", err)
		}
		out := string(outBytes)
		if strings.Contains(out, "104.199.65.124") {
			t.Errorf("old managed IP should be stripped from CR-only file:\n%q", out)
		}
		for _, want := range []string{"127.0.0.1 localhost", "140.82.121.4 github.com", "185.233.200.10 spotify.com"} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in %q", want, out)
			}
		}
	})

	t.Run("mapped IPv6 sinkhole is preserved and invalid IP token is false", func(t *testing.T) {
		t.Parallel()
		if !isSinkholeIP("::ffff:127.0.0.1") {
			t.Error("expected ::ffff:127.0.0.1 to be recognized as sinkhole")
		}
		if !isSinkholeIP("::ffff:0.0.0.0") {
			t.Error("expected ::ffff:0.0.0.0 to be recognized as sinkhole")
		}
		if isSinkholeIP("not-an-ip") {
			t.Error("expected invalid IP token to return false")
		}
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		backupDir := filepath.Join(tmpDir, "backups")
		initial := "::ffff:127.0.0.1 spotify.com # mapped sinkhole\n127.0.0.1 localhost\n"
		if err := os.WriteFile(hostsPath, []byte(initial), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}
		if err := Update(hostsPath, backupDir, "185.233.200.10", []string{"open.spotify.com"}, testManagedHosts); err != nil {
			t.Fatalf("Update failed: %v", err)
		}
		outBytes, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatalf("read hosts: %v", err)
		}
		if !strings.Contains(string(outBytes), "::ffff:127.0.0.1 spotify.com # mapped sinkhole") {
			t.Errorf("mapped IPv6 sinkhole entry lost:\n%s", string(outBytes))
		}
	})

	t.Run("mismatched legacy and new markers do not swallow user lines", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		backupDir := filepath.Join(tmpDir, "backups")
		initial := strings.Join([]string{
			"127.0.0.1 localhost",
			legacyBeginMarker,
			"104.199.65.124 spotify.com",
			"140.82.121.4 github.com",
			EndMarker,
			"162.159.135.42 discord.com",
			"",
		}, "\n")
		if err := os.WriteFile(hostsPath, []byte(initial), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}
		if err := Update(hostsPath, backupDir, "185.233.200.10", []string{"spotify.com"}, testManagedHosts); err != nil {
			t.Fatalf("Update failed: %v", err)
		}
		outBytes, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatalf("read hosts: %v", err)
		}
		out := string(outBytes)
		if strings.Contains(out, legacyBeginMarker) || strings.Contains(out, "104.199.65.124") {
			t.Errorf("mismatched legacy marker / old IP should be stripped:\n%s", out)
		}
		for _, want := range []string{"127.0.0.1 localhost", "140.82.121.4 github.com", "162.159.135.42 discord.com"} {
			if !strings.Contains(out, want) {
				t.Errorf("user line %q swallowed by mismatched markers:\n%s", want, out)
			}
		}
	})
}

func TestRemoveManaged_EmptyAllManagedAndCRLF(t *testing.T) {
	t.Parallel()

	t.Run("empty file stays empty", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		if err := os.WriteFile(hostsPath, nil, 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}
		if err := RemoveManaged(hostsPath, filepath.Join(tmpDir, "backups"), testManagedHosts); err != nil {
			t.Fatalf("RemoveManaged failed: %v", err)
		}
		out, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatalf("read hosts: %v", err)
		}
		if len(out) != 0 {
			t.Errorf("expected empty output, got %q", string(out))
		}
	})

	t.Run("all-managed CRLF file becomes empty", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		initial := strings.Join([]string{BeginMarker, "185.233.200.10 spotify.com", EndMarker, ""}, "\r\n")
		if err := os.WriteFile(hostsPath, []byte(initial), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}
		if err := RemoveManaged(hostsPath, filepath.Join(tmpDir, "backups"), testManagedHosts); err != nil {
			t.Fatalf("RemoveManaged failed: %v", err)
		}
		out, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatalf("read hosts: %v", err)
		}
		if len(out) != 0 {
			t.Errorf("expected empty output, got %q", string(out))
		}
	})

	t.Run("CRLF preserved when user lines remain", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		initial := strings.Join([]string{"127.0.0.1 localhost", BeginMarker, "185.233.200.10 spotify.com", EndMarker, "140.82.121.4 github.com", ""}, "\r\n")
		if err := os.WriteFile(hostsPath, []byte(initial), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}
		if err := RemoveManaged(hostsPath, filepath.Join(tmpDir, "backups"), testManagedHosts); err != nil {
			t.Fatalf("RemoveManaged failed: %v", err)
		}
		out, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatalf("read hosts: %v", err)
		}
		want := "127.0.0.1 localhost\r\n140.82.121.4 github.com\r\n"
		if string(out) != want {
			t.Errorf("got %q; want %q", string(out), want)
		}
	})
}

func TestWindowsPathsAndFlushDNSWith(t *testing.T) {
	t.Parallel()

	if got := windowsHostsPathFromDir(`C:\Windows\System32`); got != `C:\Windows\System32\drivers\etc\hosts` {
		t.Errorf("windowsHostsPathFromDir = %q", got)
	}
	if got := windowsHostsPathFromDir(`C:\Windows\System32\`); got != `C:\Windows\System32\drivers\etc\hosts` {
		t.Errorf("windowsHostsPathFromDir trailing slash = %q", got)
	}
	if got := ipconfigPathFromDir(`D:\Win\System32`); got != `D:\Win\System32\ipconfig.exe` {
		t.Errorf("ipconfigPathFromDir = %q", got)
	}
	if got := ipconfigPathFromDir(""); got != "ipconfig.exe" {
		t.Errorf("ipconfigPathFromDir empty = %q", got)
	}

	t.Run("flushDNSWith success", func(t *testing.T) {
		t.Parallel()
		var gotPath string
		var gotArgs []string
		err := flushDNSWith(context.Background(), `C:\Windows\System32\ipconfig.exe`, func(_ context.Context, path string, args ...string) ([]byte, error) {
			gotPath, gotArgs = path, args
			return []byte("ok"), nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotPath != `C:\Windows\System32\ipconfig.exe` || len(gotArgs) != 1 || gotArgs[0] != "/flushdns" {
			t.Errorf("unexpected runner call: path=%q args=%v", gotPath, gotArgs)
		}
	})

	t.Run("flushDNSWith error includes output", func(t *testing.T) {
		t.Parallel()
		err := flushDNSWith(context.Background(), `C:\Windows\System32\ipconfig.exe`, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return []byte("failed output"), errors.New("exit status 1")
		})
		if err == nil || !strings.Contains(err.Error(), "failed output") {
			t.Fatalf("expected error containing output, got: %v", err)
		}
	})
}

func TestAtomicWriteFile_DirectoryTargetLeavesNoTempFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "dir-target")
	if err := os.Mkdir(target, 0755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	if err := atomicWriteFile(target, []byte("data"), 0644); err == nil {
		t.Fatal("expected error when target is directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".hosts-") && strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("leftover temp file found: %s", e.Name())
		}
	}
}

func TestUpdate_ReplacesLegacyMarkerBlockPreservingUserAndAdblock(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	hostsPath := filepath.Join(tmpDir, "hosts")
	backupDir := filepath.Join(tmpDir, "backups")

	initial := strings.Join([]string{
		"127.0.0.1 localhost",
		"0.0.0.0 spotify.com # adblock sinkhole",
		"140.82.121.4 github.com",
		legacyBeginMarker,
		"104.199.65.124 spotify.com",
		"104.199.65.124 open.spotify.com",
		"104.199.65.124 legacy-only.example",
		legacyEndMarker,
		"162.159.135.42 discord.com",
		"",
	}, "\n")

	if err := os.WriteFile(hostsPath, []byte(initial), 0644); err != nil {
		t.Fatalf("write initial hosts: %v", err)
	}

	if err := Update(hostsPath, backupDir, "185.233.200.10", []string{"spotify.com", "open.spotify.com"}, testManagedHosts); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	gotBytes, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatalf("read hosts: %v", err)
	}
	got := string(gotBytes)

	mustContain := []string{
		"127.0.0.1 localhost",
		"0.0.0.0 spotify.com # adblock sinkhole",
		"140.82.121.4 github.com",
		"162.159.135.42 discord.com",
		BeginMarker,
		"185.233.200.10 spotify.com",
		"185.233.200.10 open.spotify.com",
		EndMarker,
	}
	for _, want := range mustContain {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}

	mustNotContain := []string{
		legacyBeginMarker,
		legacyEndMarker,
		"104.199.65.124",
		"legacy-only.example",
	}
	for _, forbidden := range mustNotContain {
		if strings.Contains(got, forbidden) {
			t.Errorf("unexpected %q in:\n%s", forbidden, got)
		}
	}
	if strings.Count(got, BeginMarker) != 1 || strings.Count(got, EndMarker) != 1 {
		t.Errorf("expected exactly 1 new managed block, got:\n%s", got)
	}

	t.Run("unclosed legacy begin preserves user lines below", func(t *testing.T) {
		t.Parallel()
		subDir := t.TempDir()
		subHosts := filepath.Join(subDir, "hosts")
		subBackups := filepath.Join(subDir, "backups")
		content := strings.Join([]string{
			"127.0.0.1 localhost",
			legacyBeginMarker,
			"104.199.65.124 spotify.com",
			"0.0.0.0 api.spotify.com # adblock",
			"140.82.121.4 github.com",
			"",
		}, "\n")
		if err := os.WriteFile(subHosts, []byte(content), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}
		if err := Update(subHosts, subBackups, "185.233.200.10", []string{"spotify.com"}, testManagedHosts); err != nil {
			t.Fatalf("Update failed: %v", err)
		}
		outBytes, err := os.ReadFile(subHosts)
		if err != nil {
			t.Fatalf("read hosts: %v", err)
		}
		out := string(outBytes)
		if strings.Contains(out, legacyBeginMarker) || strings.Contains(out, "104.199.65.124") {
			t.Errorf("expected legacy begin and old managed entry removed:\n%s", out)
		}
		for _, want := range []string{"0.0.0.0 api.spotify.com # adblock", "140.82.121.4 github.com", BeginMarker, EndMarker} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in:\n%s", want, out)
			}
		}
	})
}

func TestReadStatus(t *testing.T) {
	t.Parallel()

	t.Run("active block with liked cover and both backups", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		backupDir := filepath.Join(tmpDir, "backups")
		if err := os.MkdirAll(backupDir, 0700); err != nil {
			t.Fatalf("mkdir backupDir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(backupDir, OrigBackupName), []byte("orig\n"), 0600); err != nil {
			t.Fatalf("write orig backup: %v", err)
		}
		if err := os.WriteFile(filepath.Join(backupDir, latestBackupName), []byte("latest\n"), 0600); err != nil {
			t.Fatalf("write latest backup: %v", err)
		}
		content := strings.Join([]string{
			"127.0.0.1 localhost",
			BeginMarker,
			"# managed comment",
			"",
			"185.233.200.10 Spotify.COM",
			"185.233.200.10 api.spotify.com misc.scdn.co # inline",
			"185.233.200.10 spotify.com",
			EndMarker,
			"",
		}, "\r\n")
		if err := os.WriteFile(hostsPath, []byte(content), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}

		st, err := ReadStatus(hostsPath, backupDir)
		if err != nil {
			t.Fatalf("ReadStatus failed: %v", err)
		}
		if !st.Active || st.IP != "185.233.200.10" || !st.HasLikedCover {
			t.Fatalf("unexpected status: %+v", st)
		}
		if !st.HasOrigBackup || !st.HasLatestBackup || st.HostsPath != hostsPath {
			t.Fatalf("unexpected backup/path flags: %+v", st)
		}
		wantDomains := []string{"spotify.com", "api.spotify.com", "misc.scdn.co"}
		if strings.Join(st.Domains, ",") != strings.Join(wantDomains, ",") {
			t.Errorf("Domains = %v; want %v", st.Domains, wantDomains)
		}
	})

	t.Run("active block without misc.scdn.co", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		content := strings.Join([]string{
			BeginMarker,
			"37.221.93.128 open.spotify.com",
			"37.221.93.128 api.spotify.com",
			EndMarker,
			"",
		}, "\n")
		if err := os.WriteFile(hostsPath, []byte(content), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}

		st, err := ReadStatus(hostsPath, "")
		if err != nil {
			t.Fatalf("ReadStatus failed: %v", err)
		}
		if !st.Active || st.IP != "37.221.93.128" || st.HasLikedCover {
			t.Fatalf("unexpected status: %+v", st)
		}
		if st.HasOrigBackup || st.HasLatestBackup {
			t.Errorf("expected no backup flags when backupDir empty: %+v", st)
		}
	})

	t.Run("legacy block used when no new block exists", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		content := strings.Join([]string{
			"127.0.0.1 localhost",
			legacyBeginMarker,
			"104.199.65.124 spotify.com",
			"104.199.65.124 misc.scdn.co",
			legacyEndMarker,
			"",
		}, "\n")
		if err := os.WriteFile(hostsPath, []byte(content), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}

		st, err := ReadStatus(hostsPath, filepath.Join(tmpDir, "missing-backups"))
		if err != nil {
			t.Fatalf("ReadStatus failed: %v", err)
		}
		if !st.Active || st.IP != "104.199.65.124" || !st.HasLikedCover {
			t.Fatalf("unexpected status: %+v", st)
		}
		if st.HasOrigBackup || st.HasLatestBackup {
			t.Errorf("expected false backup flags for missing backupDir: %+v", st)
		}
	})

	t.Run("new block takes precedence over legacy block", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		content := strings.Join([]string{
			legacyBeginMarker,
			"104.199.65.124 legacy.spotify.com",
			legacyEndMarker,
			BeginMarker,
			"185.233.200.10 open.spotify.com",
			EndMarker,
			"",
		}, "\n")
		if err := os.WriteFile(hostsPath, []byte(content), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}

		st, err := ReadStatus(hostsPath, "")
		if err != nil {
			t.Fatalf("ReadStatus failed: %v", err)
		}
		if !st.Active || st.IP != "185.233.200.10" || len(st.Domains) != 1 || st.Domains[0] != "open.spotify.com" {
			t.Fatalf("expected new block to win, got: %+v", st)
		}
	})

	t.Run("clean unmanaged hosts and backup directory is not a file", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		backupDir := filepath.Join(tmpDir, "backups")
		if err := os.MkdirAll(filepath.Join(backupDir, OrigBackupName), 0700); err != nil {
			t.Fatalf("mkdir fake orig backup: %v", err)
		}
		if err := os.WriteFile(filepath.Join(backupDir, latestBackupName), []byte("latest\n"), 0600); err != nil {
			t.Fatalf("write latest backup: %v", err)
		}
		if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\n140.82.121.4 github.com\n"), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}

		st, err := ReadStatus(hostsPath, backupDir)
		if err != nil {
			t.Fatalf("ReadStatus failed: %v", err)
		}
		if st.Active || st.IP != "" || len(st.Domains) != 0 || st.HasLikedCover {
			t.Fatalf("expected inactive status: %+v", st)
		}
		if st.HasOrigBackup || !st.HasLatestBackup {
			t.Errorf("expected HasOrigBackup=false (dir) and HasLatestBackup=true: %+v", st)
		}
	})

	t.Run("BOM-prefixed hosts with managed block on line 1", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		content := utf8BOM + strings.Join([]string{
			BeginMarker,
			"185.233.200.10 spotify.com",
			EndMarker,
			"",
		}, "\n")
		if err := os.WriteFile(hostsPath, []byte(content), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}

		st, err := ReadStatus(hostsPath, "")
		if err != nil {
			t.Fatalf("ReadStatus failed: %v", err)
		}
		if !st.Active || st.IP != "185.233.200.10" || len(st.Domains) != 1 || st.Domains[0] != "spotify.com" {
			t.Fatalf("BOM broke parsing: %+v", st)
		}
	})

	t.Run("missing hosts file returns inactive status and backup flags", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		backupDir := filepath.Join(tmpDir, "backups")
		if err := os.MkdirAll(backupDir, 0700); err != nil {
			t.Fatalf("mkdir backupDir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(backupDir, OrigBackupName), []byte("orig\n"), 0600); err != nil {
			t.Fatalf("write orig backup: %v", err)
		}
		hostsPath := filepath.Join(tmpDir, "missing-hosts")

		st, err := ReadStatus(hostsPath, backupDir)
		if err != nil {
			t.Fatalf("expected nil error for missing hosts file, got: %v", err)
		}
		if st.Active || !st.HasOrigBackup || st.HasLatestBackup || st.HostsPath != hostsPath {
			t.Fatalf("unexpected status for missing hosts: %+v", st)
		}
	})

	t.Run("non-regular hosts file returns error", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		if _, err := ReadStatus(tmpDir, ""); err == nil {
			t.Fatal("expected error when hostsPath is a directory")
		}
	})

	t.Run("ignores invalid IP tokens and unclosed markers", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		hostsPath := filepath.Join(tmpDir, "hosts")
		content := strings.Join([]string{
			BeginMarker,
			"not-an-ip spotify.com",
			"185.233.200.10",
			EndMarker,
			BeginMarker,
			"185.233.200.10 unclosed.example",
			"",
		}, "\n")
		if err := os.WriteFile(hostsPath, []byte(content), 0644); err != nil {
			t.Fatalf("write hosts: %v", err)
		}

		st, err := ReadStatus(hostsPath, "")
		if err != nil {
			t.Fatalf("ReadStatus failed: %v", err)
		}
		if st.Active || len(st.Domains) != 0 {
			t.Fatalf("expected inactive status for invalid/unclosed entries: %+v", st)
		}
	})
}
