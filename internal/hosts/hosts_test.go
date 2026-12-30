package hosts

import (
	"context"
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
	if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\n"), 0644); err != nil {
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
		{name: "domain label too long", ip: "185.233.200.10", domains: []string{strings.Repeat("a", 64) + ".com"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := Update(hostsPath, backupDir, tt.ip, tt.domains, testManagedHosts); err == nil {
				t.Errorf("expected error for ip=%q domains=%v, got nil", tt.ip, tt.domains)
			}
		})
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
