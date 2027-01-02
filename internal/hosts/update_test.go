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

func TestAlreadyMatchesManaged_Semantics(t *testing.T) {
	t.Parallel()
	domains := []string{"Spotify.com", "api.spotify.com"}
	block := func(inner string) string { return BeginMarker + "\n" + inner + EndMarker + "\n" }
	tests := []struct {
		name    string
		content string
		ip      string
		domains []string
		want    bool
	}{
		{"all match", "\xef\xbb\xbf127.0.0.1 localhost\r\n# BEGIN Spotify-ipfinder\r\n" + testSpotifyIP + " spotify.com API.spotify.com\r\n# END Spotify-ipfinder\r\n", testSpotifyIP, domains, true},
		{"unmanaged lines without block do not match", testSpotifyIP + " spotify.com api.spotify.com\n", testSpotifyIP, domains, false},
		{"first occurrence wins", block(testSpotifyIP + " spotify.com\n1.2.3.4 spotify.com api.spotify.com\n"), testSpotifyIP, domains, false},
		{"first occurrence is sinkhole outside matching block", "0.0.0.0 spotify.com\n" + block(testSpotifyIP+" spotify.com api.spotify.com\n"), testSpotifyIP, domains, true},
		{"missing domain", block(testSpotifyIP + " spotify.com\n"), testSpotifyIP, domains, false},
		{"extra stale domain in block", block(testSpotifyIP + " spotify.com api.spotify.com misc.scdn.co\n"), testSpotifyIP, domains, false},
		{"comment ignored", block("# " + testSpotifyIP + " spotify.com api.spotify.com\n"), testSpotifyIP, domains, false},
		{"bad line ignored", "garbage line here\nsingle\n" + block(testSpotifyIP+" spotify.com api.spotify.com # c\n"), testSpotifyIP, domains, true},
		{"mapped ipv6", block("::ffff:" + testSpotifyIP + " spotify.com api.spotify.com\n"), testSpotifyIP, domains, true},
		{"bad ip", block(testSpotifyIP + " spotify.com\n"), "nope", domains, false},
		{"no domains", block(testSpotifyIP + " spotify.com\n"), testSpotifyIP, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := writeTestHosts(t, tt.content)
			if got := AlreadyMatchesManaged(p, tt.ip, tt.domains, nil); got != tt.want {
				t.Fatalf("AlreadyMatchesManaged = %v; want %v", got, tt.want)
			}
		})
	}
	if AlreadyMatchesManaged(filepath.Join(t.TempDir(), "missing"), testSpotifyIP, domains, nil) {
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
	orig := "127.0.0.1 localhost\n" + BeginMarker + "\n" + testSpotifyIP + " spotify.com\n" + EndMarker + "\n"
	hp := writeTestHosts(t, orig)
	backupDir := filepath.Join(t.TempDir(), "bk")
	changed, err := UpdateWithOptions(hp, backupDir, testSpotifyIP, []string{"spotify.com"}, []string{"spotify.com"}, 5, false)
	if err != nil || changed {
		t.Fatalf("UpdateWithOptions = (%v, %v); want (false, nil)", changed, err)
	}
	if _, err := os.Stat(backupDir); !os.IsNotExist(err) {
		t.Fatalf("backup dir must not be created on no-op: %v", err)
	}
	data, _ := os.ReadFile(hp)
	if string(data) != orig {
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

func TestBuildUpdatedHostsMap_BOMOnlyFile(t *testing.T) {
	t.Parallel()
	out, err := buildUpdatedHostsMap([]byte("\xef\xbb\xbf"), testSpotifyIP, []string{"a.com"}, nil, nil)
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
		{Line: 12, IP: "8.8.8.8", Host: "spotify.com"},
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

func TestFindConflicts_CoverFallback(t *testing.T) {
	t.Parallel()
	const (
		fallbackIP = "104.199.65.124"
		otherIP    = "34.117.186.192"
	)

	t.Run("exempts valid public cover fallback even when listed first", func(t *testing.T) {
		t.Parallel()
		hp := writeTestHosts(t, strings.Join([]string{
			BeginMarker,
			fallbackIP + " misc.scdn.co",
			fallbackIP + " i.scdn.co",
			testSpotifyIP + " api.spotify.com",
			testSpotifyIP + " open.spotify.com",
			EndMarker,
			"",
		}, "\n"))
		got, err := FindConflicts(hp, []string{"api.spotify.com", "open.spotify.com", "misc.scdn.co", "i.scdn.co"})
		if err != nil {
			t.Fatalf("FindConflicts: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 conflicts, got %+v", got)
		}
	})

	t.Run("flags mixed api/open IPs while exempting cover fallback", func(t *testing.T) {
		t.Parallel()
		hp := writeTestHosts(t, strings.Join([]string{
			BeginMarker,
			fallbackIP + " misc.scdn.co",
			fallbackIP + " i.scdn.co",
			testSpotifyIP + " api.spotify.com",
			otherIP + " open.spotify.com",
			EndMarker,
			"",
		}, "\n"))
		got, err := FindConflicts(hp, []string{"api.spotify.com", "open.spotify.com", "misc.scdn.co", "i.scdn.co"})
		if err != nil {
			t.Fatalf("FindConflicts: %v", err)
		}
		want := []Conflict{{Line: 5, IP: otherIP, Host: "open.spotify.com"}}
		if len(got) != len(want) || got[0] != want[0] {
			t.Fatalf("conflicts = %+v; want %+v", got, want)
		}
	})

	t.Run("flags non-public cover fallback IP and non-cover host on shared line", func(t *testing.T) {
		t.Parallel()
		hp := writeTestHosts(t, strings.Join([]string{
			BeginMarker,
			testSpotifyIP + " api.spotify.com",
			"10.0.0.1 misc.scdn.co",
			fallbackIP + " i.scdn.co open.spotify.com",
			EndMarker,
			"",
		}, "\n"))
		got, err := FindConflicts(hp, []string{"api.spotify.com", "open.spotify.com", "misc.scdn.co", "i.scdn.co"})
		if err != nil {
			t.Fatalf("FindConflicts: %v", err)
		}
		want := []Conflict{
			{Line: 3, IP: "10.0.0.1", Host: "misc.scdn.co"},
			{Line: 4, IP: fallbackIP, Host: "open.spotify.com"},
		}
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
			t.Fatalf("conflicts = %+v; want %+v", got, want)
		}
	})
}

func TestDefaultRunIPConfig_MissingBinary(t *testing.T) {
	t.Parallel()
	_, err := defaultRunIPConfig(t.Context(), filepath.Join(t.TempDir(), "no-such-ipconfig"), "/flushdns")
	if err == nil {
		t.Fatal("expected error running missing binary")
	}
}

func TestUpdateAndMatchWithDomainIPs(t *testing.T) {
	t.Parallel()
	const fallbackIP = "104.199.65.124"
	hp := writeTestHosts(t, "127.0.0.1 localhost\n")
	bk := filepath.Join(t.TempDir(), "bk")
	passed := []string{"api.spotify.com", "open.spotify.com", "i.scdn.co"}
	overrides := map[string]string{
		"I.SCDN.CO":    fallbackIP,
		"misc.scdn.co": fallbackIP,
	}
	managed := []string{"api.spotify.com", "open.spotify.com", "i.scdn.co", "misc.scdn.co"}

	changed, err := UpdateWithDomainIPs(hp, bk, testSpotifyIP, passed, overrides, managed, 5, false)
	if err != nil || !changed {
		t.Fatalf("UpdateWithDomainIPs = (%v, %v); want (true, nil)", changed, err)
	}
	out, _ := os.ReadFile(hp)
	norm := strings.ReplaceAll(string(out), "\r\n", "\n")
	want := strings.Join([]string{
		"127.0.0.1 localhost",
		"",
		BeginMarker,
		testSpotifyIP + " api.spotify.com",
		testSpotifyIP + " open.spotify.com",
		fallbackIP + " i.scdn.co",
		fallbackIP + " misc.scdn.co",
		EndMarker,
		"",
	}, "\n")
	if norm != want {
		t.Fatalf("hosts = %q; want %q", norm, want)
	}

	if !AlreadyMatchesDomainIPs(hp, testSpotifyIP, passed, overrides, managed) {
		t.Fatal("AlreadyMatchesDomainIPs returned false for matching multi-IP block")
	}
	// Second run with force=false skips disk rewrite.
	changed, err = UpdateWithDomainIPs(hp, bk, testSpotifyIP, passed, overrides, managed, 5, false)
	if err != nil || changed {
		t.Fatalf("idempotent UpdateWithDomainIPs = (%v, %v); want (false, nil)", changed, err)
	}
	// Single-IP check must reject mixed block.
	if AlreadyMatchesManaged(hp, testSpotifyIP, passed, managed) {
		t.Fatal("AlreadyMatchesManaged must reject mixed-IP block when no overrides supplied")
	}

	// Non-sinkhole conflict outside with wrong IP must return false.
	conflictHP := writeTestHosts(t, "1.2.3.4 misc.scdn.co\n"+norm)
	if AlreadyMatchesDomainIPs(conflictHP, testSpotifyIP, passed, overrides, managed) {
		t.Fatal("expected outside conflict to fail AlreadyMatchesDomainIPs")
	}
	// Matching override IP outside must still pass.
	sameOutsideHP := writeTestHosts(t, fallbackIP+" misc.scdn.co\n"+norm)
	if !AlreadyMatchesDomainIPs(sameOutsideHP, testSpotifyIP, passed, overrides, managed) {
		t.Fatal("expected matching outside override IP to pass")
	}

	// Validation errors.
	if _, err := UpdateWithDomainIPs(hp, bk, testSpotifyIP, passed, map[string]string{"misc.scdn.co": "10.0.0.1"}, managed, 5, false); err == nil {
		t.Error("expected private override IP error")
	}
	if _, err := UpdateWithDomainIPs(hp, bk, testSpotifyIP, passed, map[string]string{"bad..host": fallbackIP}, managed, 5, false); err == nil {
		t.Error("expected invalid override hostname error")
	}
	if _, err := UpdateWithDomainIPs(hp, bk, testSpotifyIP, passed, map[string]string{"evil.example": fallbackIP}, managed, 5, false); err == nil {
		t.Error("expected non-Spotify override hostname error")
	}
	if AlreadyMatchesDomainIPs(hp, testSpotifyIP, passed, map[string]string{"evil.example": fallbackIP}, managed) {
		t.Error("expected non-Spotify override to return false in AlreadyMatchesDomainIPs")
	}
	if AlreadyMatchesDomainIPs(hp, testSpotifyIP, passed, map[string]string{"misc.scdn.co": "not-an-ip"}, managed) {
		t.Error("expected invalid override IP to return false in AlreadyMatchesDomainIPs")
	}
}

func TestReadStatus_PrimaryIPWithCoverFallback(t *testing.T) {
	t.Parallel()
	const fallbackIP = "104.199.65.124"

	t.Run("prefers api.spotify.com even when cover fallback is listed first", func(t *testing.T) {
		t.Parallel()
		hp := writeTestHosts(t, strings.Join([]string{
			BeginMarker,
			fallbackIP + " misc.scdn.co",
			fallbackIP + " i.scdn.co",
			testSpotifyIP + " open.spotify.com",
			testSpotifyIP + " api.spotify.com",
			EndMarker,
			"",
		}, "\n"))
		st, err := ReadStatus(hp, "")
		if err != nil {
			t.Fatalf("ReadStatus: %v", err)
		}
		if !st.Active || st.IP != testSpotifyIP || !st.HasLikedCover || !st.MixedIPs {
			t.Fatalf("unexpected status: %+v", st)
		}
	})

	t.Run("falls back to open.spotify.com when api.spotify.com absent", func(t *testing.T) {
		t.Parallel()
		hp := writeTestHosts(t, strings.Join([]string{
			BeginMarker,
			fallbackIP + " misc.scdn.co",
			testSpotifyIP + " open.spotify.com",
			EndMarker,
			"",
		}, "\n"))
		st, err := ReadStatus(hp, "")
		if err != nil {
			t.Fatalf("ReadStatus: %v", err)
		}
		if !st.Active || st.IP != testSpotifyIP || !st.HasLikedCover || !st.MixedIPs {
			t.Fatalf("unexpected status: %+v", st)
		}
	})

	t.Run("falls back to majority IP when neither api nor open present", func(t *testing.T) {
		t.Parallel()
		hp := writeTestHosts(t, strings.Join([]string{
			BeginMarker,
			fallbackIP + " misc.scdn.co",
			testSpotifyIP + " accounts.spotify.com",
			testSpotifyIP + " login5.spotify.com",
			EndMarker,
			"",
		}, "\n"))
		st, err := ReadStatus(hp, "")
		if err != nil {
			t.Fatalf("ReadStatus: %v", err)
		}
		if !st.Active || st.IP != testSpotifyIP || !st.HasLikedCover || !st.MixedIPs {
			t.Fatalf("unexpected status: %+v", st)
		}
	})
}
