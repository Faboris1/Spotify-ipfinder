package hosts

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRestore_PreservesLatestBackupOnTargetReplaceFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hostsDir := filepath.Join(dir, "hosts_is_dir")
	if err := os.Mkdir(hostsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	latest := filepath.Join(dir, latestBackupName)
	const origLatest = "127.0.0.1 localhost\n# keep me\n"
	if err := os.WriteFile(latest, []byte(origLatest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Restore(hostsDir, latest); err == nil {
		t.Fatal("expected Restore to fail when target is a directory")
	}
	got, err := os.ReadFile(latest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != origLatest {
		t.Fatalf("hosts.backup was clobbered on failed Restore: got %q; want %q", string(got), origLatest)
	}
}

func TestRestore_FromLatestBackupSwapsAtomically(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hp := filepath.Join(dir, "hosts")
	latest := filepath.Join(dir, latestBackupName)
	const curHosts = "127.0.0.1 localhost\n# current\n"
	const backupHosts = "127.0.0.1 localhost\n# previous\n"
	if err := os.WriteFile(hp, []byte(curHosts), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(latest, []byte(backupHosts), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Restore(hp, latest); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	gotHosts, _ := os.ReadFile(hp)
	gotLatest, _ := os.ReadFile(latest)
	if string(gotHosts) != backupHosts {
		t.Fatalf("hosts = %q; want %q", string(gotHosts), backupHosts)
	}
	if string(gotLatest) != curHosts {
		t.Fatalf("hosts.backup = %q; want %q", string(gotLatest), curHosts)
	}
}

func TestRestore_AllowsEmptyAndWhitespaceOrigBackup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		data string
	}{
		{"empty", ""},
		{"whitespace", "\xef\xbb\xbf  \t\r\n  "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			hp := filepath.Join(dir, "hosts")
			if err := os.WriteFile(hp, []byte("127.0.0.1 localhost\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			origBackup := filepath.Join(dir, OrigBackupName)
			if err := os.WriteFile(origBackup, []byte(tc.data), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := Restore(hp, origBackup); err != nil {
				t.Fatalf("Restore(%s orig backup): %v", tc.name, err)
			}
			got, _ := os.ReadFile(hp)
			if string(got) != tc.data {
				t.Fatalf("hosts = %q; want %q", string(got), tc.data)
			}
		})
	}
}

func TestCoexistingModernAndLegacyBlocksDetected(t *testing.T) {
	t.Parallel()
	const otherIP = "104.199.65.124"
	content := strings.Join([]string{
		"127.0.0.1 localhost",
		legacyBeginMarker,
		otherIP + " open.spotify.com",
		legacyEndMarker,
		BeginMarker,
		testSpotifyIP + " open.spotify.com",
		testSpotifyIP + " api.spotify.com",
		EndMarker,
		"",
	}, "\n")
	hp := writeTestHosts(t, content)
	managed := []string{"open.spotify.com", "api.spotify.com"}

	st, err := ReadStatus(hp, "")
	if err != nil {
		t.Fatal(err)
	}
	if !st.MixedIPs || !st.Shadowed {
		t.Fatalf("ReadStatus = %+v; want MixedIPs=true Shadowed=true", st)
	}
	conflicts, err := FindConflicts(hp, managed)
	if err != nil {
		t.Fatal(err)
	}
	foundLegacy := false
	for _, c := range conflicts {
		if c.Line == 3 && c.IP == otherIP && c.Host == "open.spotify.com" {
			foundLegacy = true
		}
	}
	if !foundLegacy {
		t.Fatalf("FindConflicts missed coexisting legacy entry: %+v", conflicts)
	}
	if AlreadyMatchesManaged(hp, testSpotifyIP, managed, managed) {
		t.Fatal("AlreadyMatchesManaged must reject coexisting legacy block")
	}
	bk := filepath.Join(t.TempDir(), "bk")
	changed, err := UpdateWithOptions(hp, bk, testSpotifyIP, managed, managed, 5, false)
	if err != nil || !changed {
		t.Fatalf("UpdateWithOptions = (%v, %v); want (true, nil)", changed, err)
	}
	after, _ := os.ReadFile(hp)
	if strings.Contains(string(after), legacyBeginMarker) {
		t.Fatalf("legacy block was not removed:\n%s", string(after))
	}
}

func TestOverrideDuplicateRogueIPDetected(t *testing.T) {
	t.Parallel()
	const coverIP = "104.199.65.124"
	const rogueIP = "34.117.186.192"
	content := strings.Join([]string{
		BeginMarker,
		testSpotifyIP + " open.spotify.com",
		testSpotifyIP + " api.spotify.com",
		rogueIP + " api.spotify.com",
		coverIP + " misc.scdn.co",
		EndMarker,
		"",
	}, "\n")
	hp := writeTestHosts(t, content)
	passed := []string{"open.spotify.com", "api.spotify.com"}
	overrides := map[string]string{"misc.scdn.co": coverIP}
	managed := []string{"open.spotify.com", "api.spotify.com", "misc.scdn.co"}

	if AlreadyMatchesDomainIPs(hp, testSpotifyIP, passed, overrides, managed) {
		t.Fatal("AlreadyMatchesDomainIPs must reject duplicate domain with rogue IP inside managed block")
	}
	bk := filepath.Join(t.TempDir(), "bk")
	changed, err := UpdateWithDomainIPs(hp, bk, testSpotifyIP, passed, overrides, managed, 5, false)
	if err != nil || !changed {
		t.Fatalf("UpdateWithDomainIPs = (%v, %v); want (true, nil)", changed, err)
	}
	after, _ := os.ReadFile(hp)
	if strings.Contains(string(after), rogueIP) {
		t.Fatalf("rogue duplicate IP survived rewrite:\n%s", string(after))
	}
}

func TestAlreadyMatchesDomainIPs_StrictValidation(t *testing.T) {
	t.Parallel()
	content := BeginMarker + "\n" + testSpotifyIP + " open.spotify.com\n" + EndMarker + "\n"
	hp := writeTestHosts(t, content)
	cases := []struct {
		name      string
		defaultIP string
		passed    []string
		overrides map[string]string
	}{
		{"private default", "10.0.0.1", []string{"open.spotify.com"}, nil},
		{"ipv6 default", "2001:db8::1", []string{"open.spotify.com"}, nil},
		{"mapped ipv6 default", "::ffff:" + testSpotifyIP, []string{"open.spotify.com"}, nil},
		{"ipv4 literal domain", testSpotifyIP, []string{"1.2.3.4"}, nil},
		{"bad domain", testSpotifyIP, []string{"bad..host"}, nil},
		{"private override", testSpotifyIP, []string{"open.spotify.com"}, map[string]string{"misc.scdn.co": "192.168.1.1"}},
		{"duplicate override case", testSpotifyIP, []string{"open.spotify.com"}, map[string]string{"misc.scdn.co": testSpotifyIP, "MISC.SCDN.CO": "104.199.65.124"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if AlreadyMatchesDomainIPs(hp, tc.defaultIP, tc.passed, tc.overrides, nil) {
				t.Fatalf("expected false for %s", tc.name)
			}
		})
	}
}

func TestUpdateWithDomainIPs_EmptyBackupDirCheckedBeforeNoOp(t *testing.T) {
	t.Parallel()
	hp := writeTestHosts(t, BeginMarker+"\n"+testSpotifyIP+" open.spotify.com\n"+EndMarker+"\n")
	if _, err := UpdateWithDomainIPs(hp, "", testSpotifyIP, []string{"open.spotify.com"}, nil, []string{"open.spotify.com"}, 5, false); err == nil {
		t.Fatal("expected empty backupDir error even when hosts already matches")
	}
}

func TestUpdateWithDomainIPs_DuplicateCaseOverrideError(t *testing.T) {
	t.Parallel()
	hp := writeTestHosts(t, "127.0.0.1 localhost\n")
	bk := filepath.Join(t.TempDir(), "bk")
	overrides := map[string]string{"misc.scdn.co": testSpotifyIP, "MISC.SCDN.CO": "104.199.65.124"}
	if _, err := UpdateWithDomainIPs(hp, bk, testSpotifyIP, []string{"open.spotify.com"}, overrides, nil, 5, false); err == nil {
		t.Fatal("expected duplicate case-differing override error")
	}
}

func TestRemoveManagedWithResult_WritesRotatingBackup(t *testing.T) {
	t.Parallel()
	hp := writeTestHosts(t, "127.0.0.1 localhost\n"+BeginMarker+"\n"+testSpotifyIP+" open.spotify.com\n"+EndMarker+"\n")
	bk := filepath.Join(t.TempDir(), "bk")
	changed, err := RemoveManagedWithResult(hp, bk, []string{"open.spotify.com"})
	if err != nil || !changed {
		t.Fatalf("RemoveManagedWithResult = (%v, %v); want (true, nil)", changed, err)
	}
	rot := listDirNames(t, filepath.Join(bk, RotatingBackupsDir))
	if len(rot) != 1 || !rotatingBackupRe.MatchString(rot[0]) {
		t.Fatalf("expected 1 rotating backup, got %v", rot)
	}
}

func TestWriteRotatingBackup_HighExistingSeqAndUTC(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rot := filepath.Join(dir, RotatingBackupsDir)
	if err := os.MkdirAll(rot, 0o700); err != nil {
		t.Fatal(err)
	}
	loc := time.FixedZone("UTC+3", 3*3600)
	localNow := time.Date(2026, 6, 1, 15, 0, 0, 0, loc)
	utcStamp := localNow.UTC().Format(rotatingTimeLayout)
	sentinel := filepath.Join(rot, "hosts_"+utcStamp+"_10000.bak")
	if err := os.WriteFile(sentinel, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeRotatingBackup(dir, []byte("new"), localNow, 20); err != nil {
		t.Fatalf("writeRotatingBackup failed with seq 10000 present: %v", err)
	}
	want := "hosts_" + utcStamp + "_10001.bak"
	if _, err := os.Stat(filepath.Join(rot, want)); err != nil {
		t.Fatalf("expected %s to be created: %v", want, err)
	}
}

func TestValidateHostname_RejectsIPv4Literal(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"1.2.3.4", "127.0.0.1", "0.0.0.0"} {
		if err := validateHostname(bad); err == nil {
			t.Errorf("validateHostname(%q) = nil; want error", bad)
		}
	}
	if err := validateHostname("api.spotify.com"); err != nil {
		t.Errorf("validateHostname(api.spotify.com): %v", err)
	}
}

func TestSplitLines_ZeroCopyParity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"a\nb\n", []string{"a", "b"}},
		{"a\r\nb\r\n", []string{"a", "b"}},
		{"a\rb\r", []string{"a", "b"}},
		{"a\r\nb", []string{"a", "b"}},
		{"single", []string{"single"}},
		{"\n", []string{""}},
	} {
		got := splitLines(tc.in)
		if !slices.Equal(got, tc.want) {
			t.Errorf("splitLines(%q) = %q; want %q", tc.in, got, tc.want)
		}
	}
}

func TestWithHostsLock_SerializesConcurrentCalls(t *testing.T) {
	t.Parallel()
	hp := filepath.Join(t.TempDir(), "hosts")
	var inCrit atomic.Int32
	var maxCrit atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 5 {
				err := withHostsLock(hp, func() error {
					cur := inCrit.Add(1)
					if cur > maxCrit.Load() {
						maxCrit.Store(cur)
					}
					time.Sleep(1 * time.Millisecond)
					inCrit.Add(-1)
					return nil
				})
				if err != nil {
					t.Errorf("withHostsLock: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	if maxCrit.Load() != 1 {
		t.Fatalf("withHostsLock allowed %d concurrent holders; want 1", maxCrit.Load())
	}
}

func TestLookupWantedHost(t *testing.T) {
	t.Parallel()
	wanted := map[string]struct{}{"open.spotify.com": {}, "api.spotify.com": {}}
	for _, tc := range []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"open.spotify.com", "open.spotify.com", true},
		{"API.SPOTIFY.COM", "api.spotify.com", true},
		{"ads-0001.tracker.example.net", "", false},
		{"ADS-0001.TRACKER.EXAMPLE.NET", "", false},
		{"", "", false},
		{strings.Repeat("a", 260), strings.Repeat("a", 260), false},
	} {
		got, ok := lookupWantedHost(tc.in, wanted)
		if ok != tc.wantOK || (ok && got != tc.want) {
			t.Errorf("lookupWantedHost(%q) = (%q, %v); want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}
