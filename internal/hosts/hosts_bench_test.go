package hosts

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
)

func buildAdblockHostsFixture(lines int, withManaged bool, ip string, managedDomains []string) []byte {
	var sb strings.Builder
	sb.Grow(lines * 36)
	sb.WriteString("# Synthetic adblock hosts fixture\r\n")
	sb.WriteString("127.0.0.1 localhost\r\n")
	sb.WriteString("::1 localhost\r\n")
	for i := range lines {
		fmt.Fprintf(&sb, "0.0.0.0 ads-%04d.tracker.example.net\r\n", i)
	}
	if withManaged {
		sb.WriteString("\r\n")
		sb.WriteString(BeginMarker)
		sb.WriteString("\r\n")
		for _, d := range managedDomains {
			fmt.Fprintf(&sb, "%s %s\r\n", ip, d)
		}
		sb.WriteString(EndMarker)
		sb.WriteString("\r\n")
	}
	return []byte(sb.String())
}

func writeBenchHostsFixture(b *testing.B, hostsPath string, data []byte) {
	b.Helper()
	if err := atomicWriteFile(hostsPath, data, 0o644); err != nil {
		b.Fatalf("write fixture: %v", err)
	}
}

func BenchmarkReadStatus_AdblockHosts(b *testing.B) {
	dir := b.TempDir()
	hostsPath := filepath.Join(dir, "hosts")
	backupDir := filepath.Join(dir, "backups")
	managed := domains.AllManagedHosts(false)
	writeBenchHostsFixture(b, hostsPath, buildAdblockHostsFixture(5000, true, "104.199.65.12", managed))

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		st, err := ReadStatus(hostsPath, backupDir)
		if err != nil {
			b.Fatalf("ReadStatus: %v", err)
		}
		if !st.Active {
			b.Fatal("expected active status")
		}
	}
}

func BenchmarkAlreadyMatches_AdblockHosts(b *testing.B) {
	dir := b.TempDir()
	hostsPath := filepath.Join(dir, "hosts")
	managed := domains.AllManagedHosts(false)
	const ip = "104.199.65.12"
	writeBenchHostsFixture(b, hostsPath, buildAdblockHostsFixture(5000, true, ip, managed))

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if !AlreadyMatchesDomainIPs(hostsPath, ip, managed, nil, managed) {
			b.Fatal("expected hosts to match")
		}
	}
}

func BenchmarkUpdateWithDomainIPs_AdblockHosts(b *testing.B) {
	managed := domains.AllManagedHosts(false)
	fixture := buildAdblockHostsFixture(5000, true, "104.199.65.12", managed)

	b.Run("no_change", func(b *testing.B) {
		dir := b.TempDir()
		hostsPath := filepath.Join(dir, "hosts")
		backupDir := filepath.Join(dir, "backups")
		writeBenchHostsFixture(b, hostsPath, fixture)

		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			changed, err := UpdateWithDomainIPs(hostsPath, backupDir, "104.199.65.12", managed, nil, managed, 5, false)
			if err != nil {
				b.Fatalf("UpdateWithDomainIPs: %v", err)
			}
			if changed {
				b.Fatal("expected unchanged hosts")
			}
		}
	})

	b.Run("rewrite", func(b *testing.B) {
		dir := b.TempDir()
		hostsPath := filepath.Join(dir, "hosts")
		backupDir := filepath.Join(dir, "backups")
		writeBenchHostsFixture(b, hostsPath, fixture)
		ips := []string{"104.199.65.12", "104.199.65.13"}
		idx := 0

		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			target := ips[idx&1]
			idx++
			if _, err := UpdateWithDomainIPs(hostsPath, backupDir, target, managed, nil, managed, 5, false); err != nil {
				b.Fatalf("UpdateWithDomainIPs: %v", err)
			}
		}
	})
}
