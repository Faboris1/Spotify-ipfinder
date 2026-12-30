package storage

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLoadIPs(t *testing.T) {
	t.Parallel()

	t.Run("missing file returns empty slice without error", func(t *testing.T) {
		t.Parallel()
		got, err := LoadIPs(filepath.Join(t.TempDir(), "does-not-exist.txt"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected empty slice, got %v", got)
		}
	})

	t.Run("parses comments whitespace filters non-public and deduplicates", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "ips.txt")
		content := strings.Join([]string{
			"# header comment",
			"  185.233.200.10   # inline comment",
			"\t104.199.65.124\tspotify.com",
			"185.233.200.10", // duplicate
			"",
			"   ",
			"0.0.0.0",
			"10.0.0.1",
			"100.64.0.1",
			"127.0.0.1",
			"169.254.1.1",
			"172.16.0.1",
			"172.31.255.254",
			"192.0.0.1",
			"192.0.2.1",
			"192.168.1.1",
			"198.18.0.1",
			"198.51.100.1",
			"203.0.113.1",
			"224.0.0.1",
			"240.0.0.1",
			"255.255.255.255",
			"::1",
			"::ffff:8.8.8.8",
			"2001:4860:4860::8888",
			"not-an-ip",
			"95.179.130.5",
			"172.15.255.255", // public boundary just below 172.16.0.0/12
			"172.32.0.1",     // public boundary just above 172.16.0.0/12
		}, "\r\n")
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatalf("write ips.txt: %v", err)
		}

		got, err := LoadIPs(path)
		if err != nil {
			t.Fatalf("LoadIPs failed: %v", err)
		}
		want := []string{
			"185.233.200.10",
			"104.199.65.124",
			"95.179.130.5",
			"172.15.255.255",
			"172.32.0.1",
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("LoadIPs() = %v; want %v", got, want)
		}
	})
	t.Run("strips UTF-8 BOM on line 1", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "bom-ips.txt")
		content := "\xef\xbb\xbf185.233.200.10\n104.199.65.124\n"
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatalf("write bom ips.txt: %v", err)
		}
		got, err := LoadIPs(path)
		if err != nil {
			t.Fatalf("LoadIPs failed: %v", err)
		}
		want := []string{"185.233.200.10", "104.199.65.124"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("LoadIPs() = %v; want %v", got, want)
		}
	})

	t.Run("non-ErrNotExist error when path is directory", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if _, err := LoadIPs(dir); err == nil {
			t.Fatal("expected error when loading directory as ips file")
		}
	})

	t.Run("rejects very long line exceeding cap", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "longline.txt")
		longLine := strings.Repeat("1", maxLineBytes+10) + "\n"
		if err := os.WriteFile(path, []byte(longLine), 0644); err != nil {
			t.Fatalf("write longline.txt: %v", err)
		}
		if _, err := LoadIPs(path); err == nil {
			t.Fatal("expected error for oversized line")
		}
	})

	t.Run("rejects oversized file exceeding cap", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "huge.txt")
		f, err := os.Create(path)
		if err != nil {
			t.Fatalf("create huge.txt: %v", err)
		}
		if err := f.Truncate(maxIPsBytes + 1); err != nil {
			_ = f.Close()
			t.Fatalf("truncate huge.txt: %v", err)
		}
		_ = f.Close()
		if _, err := LoadIPs(path); err == nil {
			t.Fatal("expected error for oversized file")
		}
	})
}

func TestAtomicWriteFile_DirectoryTargetLeavesNoTempFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "target-dir")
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
		if strings.HasPrefix(e.Name(), ".storage-") && strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("leftover temp file found: %s", e.Name())
		}
	}
}

func TestSaveIPs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		existing  []string
		working   []string
		pruneDead bool
		want      []string
	}{
		{
			name:      "empty working never wipes existing with pruneDead true",
			existing:  []string{"185.233.200.10", "104.199.65.124", "185.233.200.10"},
			working:   nil,
			pruneDead: true,
			want:      []string{"185.233.200.10", "104.199.65.124"},
		},
		{
			name:      "empty working never wipes existing with pruneDead false",
			existing:  []string{"185.233.200.10"},
			working:   []string{},
			pruneDead: false,
			want:      []string{"185.233.200.10"},
		},
		{
			name:      "only invalid working treated as empty working",
			existing:  []string{"185.233.200.10"},
			working:   []string{"127.0.0.1", "invalid"},
			pruneDead: true,
			want:      []string{"185.233.200.10"},
		},
		{
			name:      "pruneDead replaces with deduplicated valid working",
			existing:  []string{"185.233.200.10", "95.179.130.5"},
			working:   []string{"104.199.65.124", "104.199.65.124", "8.8.8.8", "10.0.0.1"},
			pruneDead: true,
			want:      []string{"104.199.65.124", "8.8.8.8"},
		},
		{
			name:      "pruneDead false appends new valid working preserving order",
			existing:  []string{"185.233.200.10", "95.179.130.5", "185.233.200.10"},
			working:   []string{"95.179.130.5", "104.199.65.124", "1.1.1.1"},
			pruneDead: false,
			want:      []string{"185.233.200.10", "95.179.130.5", "104.199.65.124", "1.1.1.1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "sub", "ips.txt")
			if err := SaveIPs(path, tt.existing, tt.working, tt.pruneDead); err != nil {
				t.Fatalf("SaveIPs failed: %v", err)
			}
			got, err := LoadIPs(path)
			if err != nil {
				t.Fatalf("LoadIPs after SaveIPs failed: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v; want %v", got, tt.want)
			}
		})
	}

	t.Run("both existing and working empty returns nil without creating empty file", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "ips.txt")
		if err := SaveIPs(path, nil, nil, true); err != nil {
			t.Fatalf("SaveIPs failed: %v", err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("expected file not to be created, stat err=%v", err)
		}
	})
}

func TestWriteResults(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "results.txt")
	ts := time.Date(2026, 12, 30, 14, 5, 6, 0, time.UTC)
	entries := []ResultEntry{
		{
			IP:            "185.233.200.10",
			PassedCount:   18,
			TotalDomains:  18,
			Latency:       42 * time.Millisecond,
			LatencyFailed: false,
			Working:       true,
			PassedDomains: []string{"spotify.com", "open.spotify.com"},
		},
		{
			IP:            "104.199.65.124",
			PassedCount:   17,
			TotalDomains:  18,
			Latency:       0,
			LatencyFailed: true,
			Working:       true,
		},
		{
			IP:            "95.179.130.5",
			PassedCount:   5,
			TotalDomains:  18,
			Latency:       120 * time.Millisecond,
			LatencyFailed: false,
			Working:       false,
			FailedDomains: []string{"open.spotify.com"},
		},
	}

	if err := WriteResults(path, ts, entries, 18, 17); err != nil {
		t.Fatalf("WriteResults failed: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read results: %v", err)
	}
	got := string(data)

	mustContain := []string{
		"2026-12-30 14:05:06",
		"18/18",
		"17/18",
		"5/18",
		"185.233.200.10",
		"104.199.65.124",
		"95.179.130.5",
		"42 мс",
		"ошибка",
		"РАБОТАЕТ",
		"не подходит",
	}
	for _, want := range mustContain {
		if !strings.Contains(got, want) {
			t.Errorf("report missing %q\nreport:\n%s", want, got)
		}
	}

	t.Run("no working IPs writes summary cleanly", func(t *testing.T) {
		t.Parallel()
		noWorkPath := filepath.Join(t.TempDir(), "results-empty.txt")
		if err := WriteResults(noWorkPath, ts, []ResultEntry{{
			IP:            "95.179.130.5",
			PassedCount:   2,
			TotalDomains:  18,
			LatencyFailed: true,
			Working:       false,
		}}, 18, 17); err != nil {
			t.Fatalf("WriteResults failed: %v", err)
		}
		b, err := os.ReadFile(noWorkPath)
		if err != nil {
			t.Fatalf("read report: %v", err)
		}
		if !strings.Contains(string(b), "не подходит") || !strings.Contains(string(b), "ошибка") {
			t.Errorf("unexpected empty-working report:\n%s", string(b))
		}
	})

	t.Run("zero TotalDomains falls back to argument", func(t *testing.T) {
		t.Parallel()
		fallbackPath := filepath.Join(t.TempDir(), "results-fallback.txt")
		if err := WriteResults(fallbackPath, ts, []ResultEntry{{
			IP:          "185.233.200.10",
			PassedCount: 15,
			Latency:     10 * time.Millisecond,
			Working:     true,
		}}, 22, 9); err != nil {
			t.Fatalf("WriteResults failed: %v", err)
		}
		b, err := os.ReadFile(fallbackPath)
		if err != nil {
			t.Fatalf("read report: %v", err)
		}
		got := string(b)
		if !strings.Contains(got, "15/22") || !strings.Contains(got, "(15/22, пинг: 10 мс)") {
			t.Errorf("expected fallback totalDomains 22 in report:\n%s", got)
		}
	})
}

func TestFormatLatency(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		d      time.Duration
		failed bool
		want   string
	}{
		{name: "failed", d: 10 * time.Millisecond, failed: true, want: "ошибка"},
		{name: "sub-ms", d: 500 * time.Microsecond, failed: false, want: "<1 мс"},
		{name: "zero", d: 0, failed: false, want: "0 мс"},
		{name: "normal", d: 42 * time.Millisecond, failed: false, want: "42 мс"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := FormatLatency(tt.d, tt.failed); got != tt.want {
				t.Errorf("FormatLatency(%v, %v) = %q; want %q", tt.d, tt.failed, got, tt.want)
			}
		})
	}
}
