package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Faboris1/Spotify-ipfinder/internal/netutil"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func newReleaseServer(t *testing.T, status int, payload any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != githubAcceptHeader {
			t.Errorf("Accept header = %q, want %q", r.Header.Get("Accept"), githubAcceptHeader)
		}
		if r.Header.Get("User-Agent") != userAgent {
			t.Errorf("User-Agent header = %q, want %q", r.Header.Get("User-Agent"), userAgent)
		}
		w.WriteHeader(status)
		switch v := payload.(type) {
		case string:
			_, _ = w.Write([]byte(v))
		default:
			_ = json.NewEncoder(w).Encode(v)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func validReleasePayload(tag, digest, body, dlURL string, size int64) releaseResponse {
	if dlURL == "" {
		dlURL = "https://github.com/Faboris1/Spotify-ipfinder/releases/download/" + tag + "/" + ExpectedAssetName
	}
	return releaseResponse{
		TagName: tag,
		HTMLURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/" + tag,
		Body:    body,
		Assets: []releaseAsset{
			{Name: "checksums.txt", BrowserDownloadURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/download/" + tag + "/checksums.txt"},
			{Name: ExpectedAssetName, BrowserDownloadURL: dlURL, Size: size, Digest: digest},
		},
	}
}

func TestFetchLatestAsset(t *testing.T) {
	hashA := sha256Hex([]byte("binary-a"))
	hashB := sha256Hex([]byte("binary-b"))

	t.Run("newer version with api digest", func(t *testing.T) {
		rel := validReleasePayload("v2.3.0", "sha256:"+strings.ToUpper(hashA), "Release notes", "", 1024)
		srv := newReleaseServer(t, http.StatusOK, rel)
		got, avail, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.2.1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !avail {
			t.Fatal("expected available=true")
		}
		if got.Tag != "v2.3.0" || got.SHA256 != hashA || got.Size != 1024 {
			t.Fatalf("unexpected asset: %+v", got)
		}
	})

	t.Run("body fallback asset line", func(t *testing.T) {
		body := fmt.Sprintf("Changes\n- `%s`: `%s`\n", ExpectedAssetName, hashA)
		srv := newReleaseServer(t, http.StatusOK, validReleasePayload("v2.3.0", "", body, "", 512))
		got, avail, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "2.2.1")
		if err != nil || !avail || got.SHA256 != hashA {
			t.Fatalf("got=%+v avail=%v err=%v", got, avail, err)
		}
	})

	t.Run("body fallback asset header next line", func(t *testing.T) {
		body := fmt.Sprintf("### SHA-256 (`%s`)\n\n`%s`\n", ExpectedAssetName, hashA)
		srv := newReleaseServer(t, http.StatusOK, validReleasePayload("v2.3.0", "", body, "", 512))
		got, avail, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.2.1")
		if err != nil || !avail || got.SHA256 != hashA {
			t.Fatalf("got=%+v avail=%v err=%v", got, avail, err)
		}
	})

	t.Run("body fallback sha256 label next line", func(t *testing.T) {
		body := "Notes\nSHA-256:\n\n" + hashB + "\n"
		srv := newReleaseServer(t, http.StatusOK, validReleasePayload("v2.3.0", "", body, "", 512))
		got, avail, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.2.1")
		if err != nil || !avail || got.SHA256 != hashB {
			t.Fatalf("got=%+v avail=%v err=%v", got, avail, err)
		}
	})

	t.Run("api and body match", func(t *testing.T) {
		body := "SHA-256: `" + hashA + "`"
		srv := newReleaseServer(t, http.StatusOK, validReleasePayload("v2.3.0", "sha256:"+hashA, body, "", 10))
		got, avail, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.2.1")
		if err != nil || !avail || got.SHA256 != hashA {
			t.Fatalf("got=%+v avail=%v err=%v", got, avail, err)
		}
	})

	t.Run("api and body conflict", func(t *testing.T) {
		body := fmt.Sprintf("%s SHA-256: %s", ExpectedAssetName, hashB)
		srv := newReleaseServer(t, http.StatusOK, validReleasePayload("v2.3.0", "sha256:"+hashA, body, "", 10))
		_, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.2.1")
		if err == nil || !strings.Contains(err.Error(), "mismatch") {
			t.Fatalf("expected mismatch error, got %v", err)
		}
	})

	t.Run("missing sha256 rejected", func(t *testing.T) {
		srv := newReleaseServer(t, http.StatusOK, validReleasePayload("v2.3.0", "", "no checksum here", "", 10))
		_, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.2.1")
		if err == nil || !strings.Contains(err.Error(), "missing SHA-256") {
			t.Fatalf("expected missing SHA-256 error, got %v", err)
		}
	})

	t.Run("same or older version returns unavailable", func(t *testing.T) {
		srv := newReleaseServer(t, http.StatusOK, validReleasePayload("v2.2.1", "", "", "", 10))
		for _, cur := range []string{"v2.2.1", "2.2.1", "v2.3.0", "dev"} {
			_, avail, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, cur)
			if err != nil || avail {
				t.Fatalf("cur=%q: expected avail=false err=nil, got avail=%v err=%v", cur, avail, err)
			}
		}
	})

	t.Run("invalid download URL rejected", func(t *testing.T) {
		badURLs := []string{
			"http://github.com/Faboris1/Spotify-ipfinder/releases/download/v2.3.0/Spotify-ipfinder.exe",
			"https://evil.example/Faboris1/Spotify-ipfinder/releases/download/v2.3.0/Spotify-ipfinder.exe",
			"https://github.com/other/repo/releases/download/v2.3.0/Spotify-ipfinder.exe",
			"https://github.com/Faboris1/Spotify-ipfinder/releases/download/../Spotify-ipfinder.exe",
			"https://github.com/Faboris1/Spotify-ipfinder/releases/download/v2.3.0\\Spotify-ipfinder.exe",
			"https://user:pass@github.com/Faboris1/Spotify-ipfinder/releases/download/v2.3.0/Spotify-ipfinder.exe",
			"https://github.com/Faboris1/Spotify-ipfinder/releases/download/v2.3.0/Spotify-ipfinder.exe\n",
		}
		for _, bad := range badURLs {
			srv := newReleaseServer(t, http.StatusOK, validReleasePayload("v2.3.0", "sha256:"+hashA, "", bad, 10))
			if _, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.2.1"); err == nil {
				t.Fatalf("expected error for bad URL %q", bad)
			}
		}
	})

	t.Run("missing exe asset rejected", func(t *testing.T) {
		rel := releaseResponse{
			TagName: "v2.3.0",
			HTMLURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.3.0",
			Assets:  []releaseAsset{{Name: "other.zip"}},
		}
		srv := newReleaseServer(t, http.StatusOK, rel)
		if _, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v2.2.1"); err == nil {
			t.Fatal("expected missing asset error")
		}
	})
}

func TestFetchLatestAssetErrorsAndValidation(t *testing.T) {
	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, _, err := FetchLatestAsset(ctx, nil, "", "v1.0.0"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	t.Run("unsafe default apiURL rejected", func(t *testing.T) {
		for _, u := range []string{
			"http://api.github.com/repos/Faboris1/Spotify-ipfinder/releases/latest",
			"https://127.0.0.1/latest",
			"https://user@api.github.com/latest",
			"https:///nohost",
		} {
			if _, _, err := FetchLatestAsset(context.Background(), nil, u, "v1.0.0"); err == nil {
				t.Fatalf("expected error for apiURL %q", u)
			}
		}
	})

	t.Run("non-200 invalid json oversized and bad fields", func(t *testing.T) {
		cases := []struct {
			name   string
			status int
			body   any
		}{
			{"status 500", http.StatusInternalServerError, "err"},
			{"bad json", http.StatusOK, "{bad"},
			{"oversized body", http.StatusOK, strings.Repeat("a", maxReleaseBodyBytes+1)},
			{"missing tag", http.StatusOK, releaseResponse{HTMLURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v1.0.0"}},
			{"bad tag", http.StatusOK, releaseResponse{TagName: "not-semver", HTMLURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v1.0.0"}},
			{"bad html_url", http.StatusOK, releaseResponse{TagName: "v2.0.0", HTMLURL: "https://evil.example/x"}},
			{"negative size", http.StatusOK, validReleasePayload("v2.0.0", "sha256:"+sha256Hex(nil), "", "", -1)},
			{"oversized asset", http.StatusOK, validReleasePayload("v2.0.0", "sha256:"+sha256Hex(nil), "", "", MaxDownloadBytes+1)},
			{"bad digest format", http.StatusOK, validReleasePayload("v2.0.0", "md5:1234", "", "", 10)},
			{"bad digest hex", http.StatusOK, validReleasePayload("v2.0.0", "sha256:zz"+strings.Repeat("0", 62), "", "", 10)},
			{"conflicting body digests for asset", http.StatusOK, validReleasePayload("v2.0.0", "", ExpectedAssetName+" "+sha256Hex([]byte("1"))+"\n"+ExpectedAssetName+" "+sha256Hex([]byte("2")), "", 10)},
			{"conflicting body label digests", http.StatusOK, validReleasePayload("v2.0.0", "", "SHA-256: "+sha256Hex([]byte("1"))+"\nSHA256: "+sha256Hex([]byte("2")), "", 10)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := newReleaseServer(t, tc.status, tc.body)
				if _, _, err := FetchLatestAsset(context.Background(), srv.Client(), srv.URL, "v1.0.0"); err == nil {
					t.Fatalf("expected error for %s", tc.name)
				}
			})
		}
	})
}

func TestDownloadAndVerify(t *testing.T) {
	payload := bytes.Repeat([]byte("spotify-updater-payload-"), 6000) // ~144 KB -> triggers throttled progress
	sum := sha256Hex(payload)

	t.Run("valid download and progress callbacks", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		dest := t.TempDir()
		var calls int
		var lastDone, lastTotal int64
		asset := ReleaseAsset{DownloadURL: srv.URL, SHA256: sum, Size: int64(len(payload))}
		path, err := DownloadAndVerify(context.Background(), srv.Client(), asset, dest, func(d, total int64) {
			calls++
			lastDone = d
			lastTotal = total
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		defer func() { _ = os.Remove(path) }()
		if calls < 2 || lastDone != int64(len(payload)) || lastTotal != int64(len(payload)) {
			t.Fatalf("unexpected progress: calls=%d lastDone=%d lastTotal=%d want=%d", calls, lastDone, lastTotal, len(payload))
		}
		if err := VerifyFileSHA256(path, sum); err != nil {
			t.Fatalf("downloaded file verification failed: %v", err)
		}
	})

	t.Run("wrong sha256 deletes temp file", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("tampered"))
		}))
		defer srv.Close()

		dest := t.TempDir()
		asset := ReleaseAsset{DownloadURL: srv.URL, SHA256: sum, Size: 8}
		if _, err := DownloadAndVerify(context.Background(), srv.Client(), asset, dest, nil); err == nil {
			t.Fatal("expected SHA-256 mismatch error")
		}
		entries, err := os.ReadDir(dest)
		if err != nil || len(entries) != 0 {
			t.Fatalf("expected temp file cleanup, got entries=%v err=%v", entries, err)
		}
	})

	t.Run("exceeds max download bytes rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", MaxDownloadBytes+1))
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		dest := t.TempDir()
		asset := ReleaseAsset{DownloadURL: srv.URL, SHA256: sum}
		if _, err := DownloadAndVerify(context.Background(), srv.Client(), asset, dest, nil); err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("expected size overflow error, got %v", err)
		}
	})

	t.Run("redirect to untrusted host blocked", func(t *testing.T) {
		evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(payload)
		}))
		defer evil.Close()

		redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, evil.URL, http.StatusFound)
		}))
		defer redir.Close()

		dest := t.TempDir()
		asset := ReleaseAsset{DownloadURL: redir.URL, SHA256: sum}
		if _, err := DownloadAndVerify(context.Background(), redir.Client(), asset, dest, nil); err == nil || !strings.Contains(err.Error(), "redirect") {
			t.Fatalf("expected blocked redirect error, got %v", err)
		}
	})

	t.Run("input and stream guards", func(t *testing.T) {
		dest := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := DownloadAndVerify(ctx, nil, ReleaseAsset{SHA256: sum}, dest, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled error, got %v", err)
		}
		if _, err := DownloadAndVerify(context.Background(), nil, ReleaseAsset{SHA256: "short"}, dest, nil); err == nil {
			t.Fatal("expected invalid SHA-256 error")
		}
		if _, err := DownloadAndVerify(context.Background(), nil, ReleaseAsset{SHA256: sum, Size: MaxDownloadBytes + 1}, dest, nil); err == nil {
			t.Fatal("expected invalid size error")
		}
		if _, err := DownloadAndVerify(context.Background(), nil, ReleaseAsset{SHA256: sum, DownloadURL: "https://evil.example/x.exe"}, dest, nil); err == nil {
			t.Fatal("expected invalid download URL error")
		}
		notDir := filepath.Join(dest, "file.txt")
		_ = os.WriteFile(notDir, []byte("x"), 0o600)
		if _, err := DownloadAndVerify(context.Background(), nil, ReleaseAsset{SHA256: sum}, notDir, nil); err == nil {
			t.Fatal("expected non-dir error")
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()
		if _, err := DownloadAndVerify(context.Background(), srv.Client(), ReleaseAsset{DownloadURL: srv.URL, SHA256: sum}, dest, nil); err == nil {
			t.Fatal("expected non-200 download error")
		}
	})

	t.Run("streaming overflow without content-length", func(t *testing.T) {
		big := &zeroReader{remaining: MaxDownloadBytes + 1}
		dest := t.TempDir()
		if _, err := streamAndVerifyTemp(context.Background(), big, dest, sum, 0, nil); err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("expected streaming overflow error, got %v", err)
		}
		entries, _ := os.ReadDir(dest)
		if len(entries) != 0 {
			t.Fatalf("expected temp cleanup after overflow, got %v", entries)
		}
	})
}

type zeroReader struct {
	remaining int64
}

func (z *zeroReader) Read(p []byte) (int, error) {
	if z.remaining <= 0 {
		return 0, errors.New("eof")
	}
	n := min(int64(len(p)), z.remaining)
	clear(p[:n])
	z.remaining -= n
	return int(n), nil
}

func TestApplyBinaryAndHelpers(t *testing.T) {
	oldBytes := []byte("old-binary")
	newBytes := []byte("new-binary-v2")
	newHash := sha256Hex(newBytes)

	t.Run("same directory replacement and cleanup", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, ExpectedAssetName)
		staged := filepath.Join(dir, "staged.exe.tmp")
		_ = os.WriteFile(target, oldBytes, 0o600)
		_ = os.WriteFile(target+".old", []byte("stale"), 0o600)
		_ = os.WriteFile(staged, newBytes, 0o600)

		if err := ApplyBinary(target, staged, newHash); err != nil {
			t.Fatalf("ApplyBinary failed: %v", err)
		}
		gotNew, _ := os.ReadFile(target)
		gotOld, _ := os.ReadFile(target + ".old")
		gotStaged, err := os.ReadFile(staged)
		if err != nil || !bytes.Equal(gotStaged, newBytes) {
			t.Fatalf("staged binary should remain intact: got=%q err=%v", gotStaged, err)
		}
		if !bytes.Equal(gotNew, newBytes) || !bytes.Equal(gotOld, oldBytes) {
			t.Fatalf("unexpected contents: new=%q old=%q", gotNew, gotOld)
		}
		CleanupOldBinary(target)
		if _, err := os.Lstat(target + ".old"); !os.IsNotExist(err) {
			t.Fatalf("expected .old removed, err=%v", err)
		}
		CleanupOldBinary("")
	})

	t.Run("same directory apply twice preserves staged binary", func(t *testing.T) {
		dir := t.TempDir()
		secDir := t.TempDir()
		target := filepath.Join(dir, ExpectedAssetName)
		secondary := filepath.Join(secDir, ExpectedAssetName)
		staged := filepath.Join(dir, "staged.exe.tmp")
		secOld := []byte("secondary-old")
		_ = os.WriteFile(target, oldBytes, 0o600)
		_ = os.WriteFile(secondary, secOld, 0o600)
		_ = os.WriteFile(staged, newBytes, 0o600)

		if err := ApplyBinary(target, staged, newHash); err != nil {
			t.Fatalf("first ApplyBinary failed: %v", err)
		}
		gotStaged, err := os.ReadFile(staged)
		if err != nil || !bytes.Equal(gotStaged, newBytes) {
			t.Fatalf("staged binary lost after first ApplyBinary: got=%q err=%v", gotStaged, err)
		}
		if err := ApplyBinary(secondary, staged, newHash); err != nil {
			t.Fatalf("second ApplyBinary failed: %v", err)
		}
		for name, tc := range map[string][]byte{
			target:             newBytes,
			target + ".old":    oldBytes,
			secondary:          newBytes,
			secondary + ".old": secOld,
			staged:             newBytes,
		} {
			got, readErr := os.ReadFile(name)
			if readErr != nil || !bytes.Equal(got, tc) {
				t.Fatalf("%s: got=%q err=%v, want=%q", name, got, readErr, tc)
			}
		}
	})

	t.Run("cross directory replacement", func(t *testing.T) {
		targetDir := t.TempDir()
		stageDir := t.TempDir()
		target := filepath.Join(targetDir, ExpectedAssetName)
		staged := filepath.Join(stageDir, "staged.exe.tmp")
		_ = os.WriteFile(target, oldBytes, 0o600)
		_ = os.WriteFile(staged, newBytes, 0o600)

		if err := ApplyBinary(target, staged, newHash); err != nil {
			t.Fatalf("cross-dir ApplyBinary failed: %v", err)
		}
		gotNew, _ := os.ReadFile(target)
		if !bytes.Equal(gotNew, newBytes) {
			t.Fatalf("got %q, want %q", gotNew, newBytes)
		}
	})

	t.Run("rollback on second rename failure", func(t *testing.T) {
		targetDir := t.TempDir()
		stageDir := t.TempDir()
		target := filepath.Join(targetDir, ExpectedAssetName)
		staged := filepath.Join(stageDir, "staged.exe.tmp")
		_ = os.WriteFile(target, oldBytes, 0o600)
		_ = os.WriteFile(staged, newBytes, 0o600)

		origRename := renameFile
		t.Cleanup(func() { renameFile = origRename })
		calls := 0
		renameFile = func(oldpath, newpath string) error {
			calls++
			if calls == 2 {
				return errors.New("simulated rename failure")
			}
			return origRename(oldpath, newpath)
		}
		err := ApplyBinary(target, staged, newHash)
		if err == nil || !strings.Contains(err.Error(), "rolled back") {
			t.Fatalf("expected rolled back error, got %v", err)
		}
		got, _ := os.ReadFile(target)
		if !bytes.Equal(got, oldBytes) {
			t.Fatalf("expected original binary restored, got %q", got)
		}
		entries, _ := os.ReadDir(targetDir)
		if len(entries) != 1 {
			t.Fatalf("expected temp file cleaned up, got %v", entries)
		}
	})

	t.Run("tampered staged binary rejected without touching target", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, ExpectedAssetName)
		staged := filepath.Join(dir, "staged.exe.tmp")
		_ = os.WriteFile(target, oldBytes, 0o600)
		_ = os.WriteFile(staged, []byte("tampered"), 0o600)

		if err := ApplyBinary(target, staged, newHash); err == nil {
			t.Fatal("expected tamper error")
		}
		got, _ := os.ReadFile(target)
		if !bytes.Equal(got, oldBytes) {
			t.Fatal("target binary was modified on failed verification")
		}
	})

	t.Run("invalid target paths and same file rejected", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, ExpectedAssetName)
		_ = os.WriteFile(target, newBytes, 0o600)

		for _, bad := range []string{"", "relative.exe", `\\server\share\app.exe`, filepath.Join(dir, "app.txt"), target + "\n"} {
			if err := ApplyBinary(bad, target, newHash); err == nil {
				t.Fatalf("expected error for target %q", bad)
			}
		}
		if err := ApplyBinary(target, target, newHash); err == nil {
			t.Fatal("expected error when staged == target")
		}
	})

	t.Run("needs elevation false on temp dir true on empty", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), ExpectedAssetName)
		if NeedsElevation(target) {
			t.Fatal("expected NeedsElevation=false on writable temp dir")
		}
		if !NeedsElevation("") {
			t.Fatal("expected NeedsElevation=true on empty path")
		}
		if !NeedsElevation(filepath.Join(t.TempDir(), "no-such-dir", ExpectedAssetName)) {
			t.Fatal("expected NeedsElevation=true on missing dir")
		}
	})

	t.Run("swap first rename failure and rollback failure", func(t *testing.T) {
		targetDir := t.TempDir()
		stageDir := t.TempDir()
		target := filepath.Join(targetDir, ExpectedAssetName)
		staged := filepath.Join(stageDir, "staged.exe.tmp")
		_ = os.WriteFile(target, oldBytes, 0o600)
		_ = os.WriteFile(staged, newBytes, 0o600)

		origRename := renameFile
		t.Cleanup(func() { renameFile = origRename })

		renameFile = func(string, string) error { return errors.New("first rename fail") }
		if err := ApplyBinary(target, staged, newHash); err == nil || !strings.Contains(err.Error(), "move current binary") {
			t.Fatalf("expected move error, got %v", err)
		}

		calls := 0
		renameFile = func(oldpath, newpath string) error {
			calls++
			if calls >= 2 {
				return errors.New("rename fail")
			}
			return origRename(oldpath, newpath)
		}
		if err := ApplyBinary(target, staged, newHash); err == nil || !strings.Contains(err.Error(), "rollback failed") {
			t.Fatalf("expected rollback failed error, got %v", err)
		}
	})

	t.Run("verify file errors and non-regular backup", func(t *testing.T) {
		dir := t.TempDir()
		if err := VerifyFileSHA256(filepath.Join(dir, "missing"), newHash); err == nil {
			t.Fatal("expected missing file error")
		}
		if err := VerifyFileSHA256(dir, newHash); err == nil {
			t.Fatal("expected directory rejection")
		}
		if err := VerifyFileSHA256(filepath.Join(dir, "x"), "bad"); err == nil {
			t.Fatal("expected invalid expected hash error")
		}
		target := filepath.Join(dir, ExpectedAssetName)
		staged := filepath.Join(dir, "staged.exe")
		_ = os.WriteFile(target, oldBytes, 0o600)
		_ = os.WriteFile(staged, newBytes, 0o600)
		if err := os.Mkdir(target+".old", 0o700); err != nil {
			t.Fatal(err)
		}
		if err := ApplyBinary(target, staged, newHash); err == nil {
			t.Fatal("expected non-regular .old dir rejected")
		}
	})
}

func TestSecurityHelpersAndSemver(t *testing.T) {
	t.Run("redirect policies and header stripping", func(t *testing.T) {
		via := make([]*http.Request, maxRedirects)
		req, _ := http.NewRequest(http.MethodGet, "https://github.com/x", nil)
		if err := checkDownloadRedirect(req, via); err == nil {
			t.Fatal("expected max redirects error")
		}
		if err := checkSafeAPIRedirect(req, via); err == nil {
			t.Fatal("expected max API redirects error")
		}

		for _, u := range []string{
			"https://github.com/a/b",
			"https://objects.githubusercontent.com/a/b",
			"https://release-assets.githubusercontent.com/a/b",
		} {
			r, _ := http.NewRequest(http.MethodGet, u, nil)
			r.Header.Set("Authorization", "Bearer secret")
			r.Header.Set("Proxy-Authorization", "Basic secret")
			r.Header.Set("Cookie", "sid=1")
			if err := checkDownloadRedirect(r, nil); err != nil {
				t.Fatalf("expected allowed redirect %q, got %v", u, err)
			}
			if r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Fatalf("sensitive headers were not stripped for %q", u)
			}
		}
		for _, bad := range []string{"http://github.com/a", "https://evil.example/a", "https://u@github.com/a"} {
			r, _ := http.NewRequest(http.MethodGet, bad, nil)
			if err := checkDownloadRedirect(r, nil); err == nil {
				t.Fatalf("expected blocked redirect %q", bad)
			}
		}
		for _, u := range []string{
			"https://api.github.com/repos/Faboris1/Spotify-ipfinder/releases/latest",
			"https://github.com/Faboris1/Spotify-ipfinder/releases/latest",
		} {
			r, _ := http.NewRequest(http.MethodGet, u, nil)
			r.Header.Set("Authorization", "Bearer secret")
			r.Header.Set("Proxy-Authorization", "Basic secret")
			r.Header.Set("Cookie", "sid=1")
			if err := checkSafeAPIRedirect(r, nil); err != nil {
				t.Fatalf("expected allowed API redirect %q, got %v", u, err)
			}
			if r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Fatalf("sensitive headers were not stripped for API redirect %q", u)
			}
		}
		for _, bad := range []string{
			"http://api.github.com/a",
			"https://127.0.0.1/a",
			"https://u@api.github.com/a",
			"https://evil.example/a",
			"https://objects.githubusercontent.com/a",
		} {
			r, _ := http.NewRequest(http.MethodGet, bad, nil)
			if err := checkSafeAPIRedirect(r, nil); err == nil {
				t.Fatalf("expected blocked API redirect %q", bad)
			}
		}
		opaqueReq := &http.Request{
			Method: http.MethodGet,
			URL:    &url.URL{Scheme: "https", Opaque: "api.github.com/a"},
			Header: make(http.Header),
		}
		if err := checkSafeAPIRedirect(opaqueReq, nil); err == nil {
			t.Fatal("expected opaque API redirect to be blocked")
		}
	})

	t.Run("ssrf dialer blocks non-public ips", func(t *testing.T) {
		blocked := []string{"127.0.0.1", "10.0.0.1", "169.254.1.1", "192.168.1.1", "172.16.0.1", "::1", "::ffff:8.8.8.8", "fe80::1", "fc00::1", "64:ff9b::127.0.0.1", "2002:7f00:1::1", "2001:db8::1"}
		for _, ipStr := range blocked {
			ip := netip.MustParseAddr(ipStr)
			if netutil.IsPublicAddr(ip) {
				t.Fatalf("expected %s to be non-public", ipStr)
			}
		}
		for _, ipStr := range []string{"1.1.1.1", "140.82.121.3", "2606:4700:4700::1111"} {
			ip := netip.MustParseAddr(ipStr)
			if !netutil.IsPublicAddr(ip) {
				t.Fatalf("expected %s to be public", ipStr)
			}
		}

		dialer := netutil.NewSafeDialContext(
			func(context.Context, string, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			},
			func(context.Context, string, string) (net.Conn, error) {
				t.Fatal("dial must not be called for private IP")
				return nil, nil
			},
			0,
		)
		if _, err := dialer(context.Background(), "tcp", "github.com:443"); err == nil {
			t.Fatal("expected dialer to reject private IP")
		}
		if _, err := dialer(context.Background(), "tcp", "127.0.0.1:443"); err == nil {
			t.Fatal("expected dialer to reject literal private IP")
		}
		if _, err := dialer(context.Background(), "tcp", "bad-addr"); err == nil {
			t.Fatal("expected dialer to reject invalid address")
		}

		called := false
		okDialer := netutil.NewSafeDialContext(
			func(context.Context, string, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
			},
			func(context.Context, string, string) (net.Conn, error) {
				called = true
				c1, c2 := net.Pipe()
				_ = c2.Close()
				return c1, nil
			},
			0,
		)
		conn, err := okDialer(context.Background(), "tcp", "example.com:443")
		if err != nil || !called {
			t.Fatalf("expected successful dial, called=%v err=%v", called, err)
		}
		_ = conn.Close()

		emptyDialer := netutil.NewSafeDialContext(
			func(context.Context, string, string) ([]netip.Addr, error) { return nil, nil },
			func(context.Context, string, string) (net.Conn, error) { return nil, nil },
			0,
		)
		if _, err := emptyDialer(context.Background(), "tcp", "example.com:443"); err == nil {
			t.Fatal("expected error for empty DNS result")
		}
		errDialer := netutil.NewSafeDialContext(
			func(context.Context, string, string) ([]netip.Addr, error) { return nil, errors.New("dns fail") },
			func(context.Context, string, string) (net.Conn, error) { return nil, nil },
			0,
		)
		if _, err := errDialer(context.Background(), "tcp", "example.com:443"); err == nil {
			t.Fatal("expected DNS error")
		}
		failDialer := netutil.NewSafeDialContext(
			func(context.Context, string, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
			},
			func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("dial refused") },
			0,
		)
		if _, err := failDialer(context.Background(), "tcp", "example.com:443"); err == nil {
			t.Fatal("expected dial error")
		}
		c, tr := newSafeClient(apiTimeout, checkSafeAPIRedirect)
		if c == nil || tr == nil {
			t.Fatal("expected non-nil safe client")
		}
		tr.CloseIdleConnections()
	})

	t.Run("semver comparisons", func(t *testing.T) {
		if CompareSemver("v1.0.0-alpha.1", "v1.0.0-alpha.2") != -1 {
			t.Fatal("expected alpha.1 < alpha.2")
		}
		if CompareSemver("v1.0.0-alpha", "v1.0.0-alpha.1") != -1 {
			t.Fatal("expected alpha < alpha.1")
		}
		if CompareSemver("v1.0.0-1", "v1.0.0-alpha") != -1 {
			t.Fatal("expected numeric pre < alpha pre")
		}
		if CompareSemver("v1.0.0-rc.1", "v1.0.0") != -1 {
			t.Fatal("expected rc.1 < release")
		}
		if CompareSemver("v1.0.0", "v1.0.0-rc.1") != 1 {
			t.Fatal("expected release > rc.1")
		}
		if CompareSemver("v1.0.0+build.1", "1.0.0+build.2") != 0 {
			t.Fatal("expected build metadata ignored")
		}
		if CompareSemver("v1.2.3", "v1.2.4") != -1 || CompareSemver("v1.2.3", "v1.3.0") != -1 || CompareSemver("v1.2.3", "v2.0.0") != -1 {
			t.Fatal("expected minor/patch/major ordering")
		}
		if _, ok := parseSemver("v1.2"); ok {
			t.Fatal("expected v1.2 invalid")
		}
		if _, ok := parseSemver("v1.2.3-"); ok {
			t.Fatal("expected trailing dash invalid")
		}
		if _, ok := parseSemver("v1.2.3-bad!"); ok {
			t.Fatal("expected invalid prerelease char rejected")
		}
		for _, bad := range []string{
			"v2.4.0+",
			`v2.4.0+"evil`,
			"v2.4.0+a b",
			"v2.4.0+a..b",
			"v2.4.0+a+b",
			"1.0.0-a..b",
			"1.0.0-.alpha",
			"1.0.0-alpha.",
		} {
			if _, ok := parseSemver(bad); ok {
				t.Errorf("expected parseSemver(%q) invalid", bad)
			}
		}
		if _, _, _, _, ok := ParseSemver("v2.4.0+build.1"); !ok {
			t.Fatal("expected valid build metadata accepted")
		}
	})
}

func TestUpdaterRegressionsH05M11L09(t *testing.T) {
	hashA := sha256Hex([]byte("bin-a"))
	hashB := sha256Hex([]byte("bin-b"))

	t.Run("H05 malformed build metadata rejected in location and release", func(t *testing.T) {
		for _, badLoc := range []string{
			"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.4.0+",
			`https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.4.0+"evil`,
			"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.4.0+a%20b",
		} {
			if _, _, ok := parseLatestTagLocation(badLoc); ok {
				t.Errorf("expected parseLatestTagLocation(%q) rejected", badLoc)
			}
		}
		rel := validReleasePayload(`v2.4.0+"evil`, "sha256:"+hashA, "", "", 10)
		if _, _, err := buildReleaseAsset(rel, "v2.3.0"); err == nil {
			t.Fatal("expected buildReleaseAsset to reject malformed build metadata")
		}
	})

	t.Run("M11 API path pinning prerelease tag and repo URL tightening", func(t *testing.T) {
		for _, badAPI := range []string{
			"https://api.github.com/repos/evil/repo/releases/latest",
			"https://api.github.com/repos/Faboris1/Spotify-ipfinder/",
			"https://api.github.com/repos/Faboris1/Spotify-ipfinder/../other/releases/latest",
		} {
			if err := validateAPIURL(badAPI); err == nil {
				t.Errorf("expected validateAPIURL(%q) rejected", badAPI)
			}
		}
		if err := validateAPIURL(LatestReleaseAPIURL); err != nil {
			t.Fatalf("expected LatestReleaseAPIURL allowed: %v", err)
		}
		// Prerelease semver tag with Prerelease=false ignored in both Stage 1 and Stage 2.
		preRel := validReleasePayload("v2.5.0-rc.1", "sha256:"+hashA, "", "", 10)
		preRel.Prerelease = false
		if _, avail, err := buildReleaseAsset(preRel, "v2.3.0"); err != nil || avail {
			t.Fatalf("expected prerelease semver tag ignored, avail=%v err=%v", avail, err)
		}
		if _, _, ok := parseLatestTagLocation("https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.5.0-rc.1"); ok {
			t.Fatal("expected Stage-1 to reject prerelease semver tag")
		}
		// Tightened validateRepoURL rejects quotes, query, fragment.
		for _, badRepo := range []string{
			`https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.4.0"`,
			"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.4.0?x=1",
			"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.4.0#frag",
		} {
			if err := validateRepoURL(badRepo, githubRepoPathPrefix, "release html_url"); err == nil {
				t.Errorf("expected validateRepoURL(%q) rejected", badRepo)
			}
		}
	})

	t.Run("L09 content-length mismatch fast-fails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "200")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("a"), 200))
		}))
		defer srv.Close()

		asset := ReleaseAsset{DownloadURL: srv.URL, SHA256: hashA, Size: 100}
		if _, err := DownloadAndVerify(context.Background(), srv.Client(), asset, t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "content length") {
			t.Fatalf("expected content length mismatch error, got %v", err)
		}
	})

	t.Run("L09 progress pct clamped and throttle preserved when stream exceeds total", func(t *testing.T) {
		payload := bytes.Repeat([]byte("x"), 256<<10) // 256 KiB
		var calls int
		var lastPct int
		got, err := copyWithHashAndProgress(context.Background(), bytes.NewBuffer(nil), bytes.NewReader(payload), 1024, func(d, tot int64) {
			calls++
			p := int(min(d*100/tot, 100))
			if p > lastPct {
				lastPct = p
			}
		})
		if err != nil {
			t.Fatalf("copyWithHashAndProgress: %v", err)
		}
		if got != sha256Hex(payload) {
			t.Fatalf("hash mismatch: got %s", got)
		}
		if calls > 6 || lastPct != 100 {
			t.Fatalf("expected throttled callbacks (<=6) and pct=100, got calls=%d lastPct=%d", calls, lastPct)
		}
	})

	t.Run("L09 extractBodySHA256 ignores unrelated hash after prose mentioning asset", func(t *testing.T) {
		body := fmt.Sprintf("Fixed startup bug in %s.\nCommit: %s\n\nSHA-256: %s\n", ExpectedAssetName, hashB, hashA)
		got, err := extractBodySHA256(body, ExpectedAssetName)
		if err != nil || got != hashA {
			t.Fatalf("got=%q err=%v; want=%q", got, err, hashA)
		}
	})

	t.Run("L08 noRedirectClient handles nil", func(t *testing.T) {
		c := noRedirectClient(nil)
		if c == nil || !errors.Is(c.CheckRedirect(nil, nil), http.ErrUseLastResponse) {
			t.Fatal("expected nil-safe noRedirectClient returning http.ErrUseLastResponse")
		}
	})
}
