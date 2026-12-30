package hosts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testSpotifyIP = "35.186.224.25"

func writeTestHosts(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAlreadyMatches(t *testing.T) {
	t.Parallel()
	domains := []string{"Spotify.com", "api.spotify.com"}
	tests := []struct {
		name    string
		content string
		ip      string
		domains []string
		want    bool
	}{
		{"all match", "\xef\xbb\xbf127.0.0.1 localhost\r\n# BEGIN Spotify-ipfinder\r\n" + testSpotifyIP + " spotify.com API.spotify.com\r\n# END Spotify-ipfinder\r\n", testSpotifyIP, domains, true},
		{"first occurrence wins", testSpotifyIP + " spotify.com\n1.2.3.4 spotify.com api.spotify.com\n", testSpotifyIP, domains, false},
		{"first occurrence is sinkhole", "0.0.0.0 spotify.com\n" + testSpotifyIP + " spotify.com api.spotify.com\n", testSpotifyIP, domains, false},
		{"missing domain", testSpotifyIP + " spotify.com\n", testSpotifyIP, domains, false},
		{"comment ignored", "# " + testSpotifyIP + " spotify.com api.spotify.com\n", testSpotifyIP, domains, false},
		{"bad line ignored", "garbage line here\nsingle\n" + testSpotifyIP + " spotify.com api.spotify.com # c\n", testSpotifyIP, domains, true},
		{"mapped ipv6", "::ffff:" + testSpotifyIP + " spotify.com api.spotify.com\n", testSpotifyIP, domains, true},
		{"bad ip", testSpotifyIP + " spotify.com\n", "nope", domains, false},
		{"no domains", testSpotifyIP + " spotify.com\n", testSpotifyIP, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := writeTestHosts(t, tt.content)
			if got := AlreadyMatches(p, tt.ip, tt.domains); got != tt.want {
				t.Fatalf("AlreadyMatches = %v; want %v", got, tt.want)
			}
		})
	}
	if AlreadyMatches(filepath.Join(t.TempDir(), "missing"), testSpotifyIP, domains) {
		t.Fatal("missing hosts must not match")
	}
}

func TestAlreadyMatchesManaged(t *testing.T) {
	t.Parallel()
	passed := []string{"spotify.com", "api.spotify.com"}
	managed := []string{"spotify.com", "api.spotify.com", "audio-ak.spotify.com"}
	clean := BeginMarker + "\n" + testSpotifyIP + " spotify.com api.spotify.com\n" + EndMarker + "\n"
	tests := []struct {
		name    string
		content string
		ip      string
		passed  []string
		managed []string
		want    bool
	}{
		{"matches clean managed hosts", "127.0.0.1 localhost\n" + clean, testSpotifyIP, passed, managed, true},
		{"rejects outside non-sinkhole on managed host not in passed", "1.2.3.4 audio-ak.spotify.com\n" + clean, testSpotifyIP, passed, managed, false},
		{"allows outside sinkhole on managed host not in passed", "0.0.0.0 audio-ak.spotify.com\n" + clean, testSpotifyIP, passed, managed, true},
		{"allows outside matching ip on managed host", testSpotifyIP + " audio-ak.spotify.com\n" + clean, testSpotifyIP, passed, managed, true},
		{"invalid ip", clean, "not-an-ip", passed, managed, false},
		{"empty domains", clean, testSpotifyIP, nil, managed, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := writeTestHosts(t, tt.content)
			if got := AlreadyMatchesManaged(p, tt.ip, tt.passed, tt.managed); got != tt.want {
				t.Fatalf("AlreadyMatchesManaged = %v; want %v", got, tt.want)
			}
		})
	}
	if AlreadyMatchesManaged(filepath.Join(t.TempDir(), "missing"), testSpotifyIP, passed, managed) {
		t.Fatal("missing hosts must not match")
	}
	if AlreadyMatchesManaged(t.TempDir(), testSpotifyIP, passed, managed) {
		t.Fatal("unreadable directory path must not match")
	}
}

func TestUpdateWithOptions_SkipsWhenAlreadyMatches(t *testing.T) {
	t.Parallel()
	hp := writeTestHosts(t, "127.0.0.1 localhost\n"+testSpotifyIP+" spotify.com\n")
	backupDir := filepath.Join(t.TempDir(), "bk")
	changed, err := UpdateWithOptions(hp, backupDir, testSpotifyIP, []string{"spotify.com"}, []string{"spotify.com"}, 5, false)
	if err != nil || changed {
		t.Fatalf("UpdateWithOptions = (%v, %v); want (false, nil)", changed, err)
	}
	if _, err := os.Stat(backupDir); !os.IsNotExist(err) {
		t.Fatalf("backup dir must not be created on no-op: %v", err)
	}
	data, _ := os.ReadFile(hp)
	if string(data) != "127.0.0.1 localhost\n"+testSpotifyIP+" spotify.com\n" {
		t.Fatalf("hosts modified: %q", data)
	}
}

func TestUpdateWithOptions_WritesAllBackups(t *testing.T) {
	t.Parallel()
	orig := "127.0.0.1 localhost\n0.0.0.0 ads.spotify.com\n1.1.1.1 spotify.com\n"
	hp := writeTestHosts(t, orig)
	backupDir := filepath.Join(t.TempDir(), "bk")
	changed, err := UpdateWithOptions(hp, backupDir, testSpotifyIP, []string{"spotify.com"}, []string{"spotify.com"}, 5, false)
	if err != nil || !changed {
		t.Fatalf("UpdateWithOptions = (%v, %v); want (true, nil)", changed, err)
	}
	out, _ := os.ReadFile(hp)
	norm := strings.ReplaceAll(string(out), "\r\n", "\n")
	want := "127.0.0.1 localhost\n0.0.0.0 ads.spotify.com\n\n" + BeginMarker + "\n" + testSpotifyIP + " spotify.com\n" + EndMarker + "\n"
	if norm != want {
		t.Fatalf("hosts = %q; want %q", norm, want)
	}
	for _, name := range []string{OrigBackupName, latestBackupName} {
		data, err := os.ReadFile(filepath.Join(backupDir, name))
		if err != nil || string(data) != orig {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
	rot := listDirNames(t, filepath.Join(backupDir, RotatingBackupsDir))
	if len(rot) != 1 || !rotatingBackupRe.MatchString(rot[0]) {
		t.Fatalf("rotating backups = %v", rot)
	}
	// force=true on already-matching hosts still rewrites and backs up.
	changed, err = UpdateWithOptions(hp, backupDir, testSpotifyIP, []string{"spotify.com"}, []string{"spotify.com"}, 5, true)
	if err != nil || !changed {
		t.Fatalf("forced UpdateWithOptions = (%v, %v)", changed, err)
	}
	if rot := listDirNames(t, filepath.Join(backupDir, RotatingBackupsDir)); len(rot) != 2 {
		t.Fatalf("rotating backups after force = %v", rot)
	}
}

func TestUpdateWithOptions_Errors(t *testing.T) {
	t.Parallel()
	hp := writeTestHosts(t, "127.0.0.1 localhost\n")
	bk := filepath.Join(t.TempDir(), "bk")
	if _, err := UpdateWithOptions(hp, bk, "10.0.0.1", []string{"a.com"}, nil, 5, false); err == nil {
		t.Error("expected invalid IP error")
	}
	if _, err := UpdateWithOptions(hp, bk, testSpotifyIP, nil, nil, 5, false); err == nil {
		t.Error("expected empty domains error")
	}
	if _, err := UpdateWithOptions(filepath.Join(t.TempDir(), "none"), bk, testSpotifyIP, []string{"a.com"}, nil, 5, false); err == nil {
		t.Error("expected missing hosts error")
	}
	if _, err := UpdateWithOptions(hp, "", testSpotifyIP, []string{"a.com"}, nil, 5, false); err == nil {
		t.Error("expected empty backupDir error")
	}
	// Rotating backup failure: "backups" is a regular file inside backupDir.
	bk2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(bk2, RotatingBackupsDir), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateWithOptions(hp, bk2, testSpotifyIP, []string{"a.com"}, nil, 5, false); err == nil {
		t.Error("expected rotating backup error")
	}
}

func TestBuildUpdatedHosts_BOMOnlyFile(t *testing.T) {
	t.Parallel()
	out, err := buildUpdatedHosts([]byte("\xef\xbb\xbf"), testSpotifyIP, []string{"a.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), utf8BOM+BeginMarker) {
		t.Fatalf("out = %q", out)
	}
}

func TestFindConflicts(t *testing.T) {
	t.Parallel()
	content := strings.Join([]string{
		"127.0.0.1 localhost",
		"1.2.3.4 spotify.com other.example # c",
		"0.0.0.0 api.spotify.com",
		"127.0.0.1 spotify.com",
		"# 5.5.5.5 spotify.com",
		"5.6.7.8 unrelated.com",
		"5.5.5.5 SPOTIFY.com api.spotify.com",
		BeginMarker,
		"9.9.9.9 spotify.com",
		EndMarker,
		legacyBeginMarker,
		"8.8.8.8 spotify.com",
		legacyEndMarker,
		"7.7.7.7 api.spotify.com",
	}, "\r\n")
	hp := writeTestHosts(t, "\xef\xbb\xbf"+content)
	got, err := FindConflicts(hp, []string{"spotify.com", " API.spotify.com "})
	if err != nil {
		t.Fatal(err)
	}
	want := []Conflict{
		{Line: 2, IP: "1.2.3.4", Host: "spotify.com"},
		{Line: 3, IP: "0.0.0.0", Host: "api.spotify.com"},
		{Line: 7, IP: "5.5.5.5", Host: "spotify.com"},
		{Line: 7, IP: "5.5.5.5", Host: "api.spotify.com"},
		{Line: 14, IP: "7.7.7.7", Host: "api.spotify.com"},
	}
	if len(got) != len(want) {
		t.Fatalf("conflicts = %+v; want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("conflict[%d] = %+v; want %+v", i, got[i], want[i])
		}
	}
}

func TestFindConflicts_MissingAndErrors(t *testing.T) {
	t.Parallel()
	got, err := FindConflicts(filepath.Join(t.TempDir(), "missing"), []string{"spotify.com"})
	if err != nil || got != nil {
		t.Fatalf("missing = (%v, %v); want (nil, nil)", got, err)
	}
	if _, err := FindConflicts(t.TempDir(), []string{"spotify.com"}); err == nil {
		t.Fatal("expected error for directory path")
	}
}

func TestDefaultRunIPConfig_MissingBinary(t *testing.T) {
	t.Parallel()
	_, err := defaultRunIPConfig(t.Context(), filepath.Join(t.TempDir(), "no-such-ipconfig"), "/flushdns")
	if err == nil {
		t.Fatal("expected error running missing binary")
	}
}
