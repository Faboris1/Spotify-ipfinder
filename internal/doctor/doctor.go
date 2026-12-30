package doctor

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/spotify"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
)

const (
	ipsFileName      = "ips.txt"
	liveProbeTimeout = 3 * time.Second
)

// Report collects the results of a read-only system and connectivity diagnosis.
type Report struct {
	HostsStatus        hosts.Status
	HostsErr           string
	Conflicts          []hosts.Conflict
	ConflictsErr       string
	LiveChecked        bool
	LiveOK             bool
	LivePing           time.Duration
	LiveCheckedIP      string
	IPv6               IPv6Status
	IsAdmin            bool
	AutostartInstalled bool
	AutostartErr       string
	SpotifyRunning     bool
	SpotifyPath        string
	DataDir            string
	DataDirWritable    bool
	SavedIPCount       int
	LoadIPsErr         string
	CurrentVersion     string
	LatestVersion      string
	UpdateAvailable    bool
	ReleaseURL         string
	UpdateCheckErr     string
}

// Deps supplies injectable probes and paths for Run. Any nil field falls back
// to the default production implementation.
type Deps struct {
	HostsPath          string
	DataDir            string
	CurrentVersion     string
	ReadStatus         func(hostsPath, backupDir string) (hosts.Status, error)
	FindConflicts      func(hostsPath string, managedHosts []string) ([]hosts.Conflict, error)
	LightCheck         func(ctx context.Context, ip string, checks []domains.DomainCheck) (bool, time.Duration)
	CheckIPv6          func(ctx context.Context, hostsActive bool) IPv6Status
	IsAdmin            func() bool
	AutostartInstalled func(ctx context.Context) bool
	AutostartQuery     func(ctx context.Context) (bool, error)
	SpotifyRunning     func() bool
	FindSpotify        func() (string, bool)
	IsDirWritable      func(dir string) bool
	LoadIPs            func(path string) ([]string, error)
	CheckUpdate        func(ctx context.Context, currentVersion string) (ReleaseInfo, bool, error)
	ManagedHosts       func() []string
}

func withDefaults(d Deps) Deps {
	if d.HostsPath == "" {
		d.HostsPath = hosts.DefaultHostsPath
	}
	if d.DataDir == "" {
		d.DataDir = config.ResolveDataDir("", false)
	}
	if d.ManagedHosts == nil {
		d.ManagedHosts = func() []string { return domains.AllManagedHosts(true) }
	}
	if d.ReadStatus == nil {
		d.ReadStatus = hosts.ReadStatus
	}
	if d.FindConflicts == nil {
		d.FindConflicts = hosts.FindConflicts
	}
	if d.LightCheck == nil {
		d.LightCheck = defaultLightCheck
	}
	if d.CheckIPv6 == nil {
		d.CheckIPv6 = defaultCheckIPv6
	}
	if d.IsAdmin == nil {
		d.IsAdmin = elevate.IsAdmin
	}
	if d.AutostartInstalled == nil {
		d.AutostartInstalled = autostart.IsInstalled
	}
	if d.SpotifyRunning == nil {
		d.SpotifyRunning = spotify.IsRunning
	}
	if d.FindSpotify == nil {
		d.FindSpotify = spotify.FindExecutable
	}
	if d.IsDirWritable == nil {
		d.IsDirWritable = checkDirWritable
	}
	if d.LoadIPs == nil {
		d.LoadIPs = storage.LoadIPs
	}
	if d.CheckUpdate == nil {
		d.CheckUpdate = defaultCheckUpdate
	}
	return d
}

func defaultLightCheck(ctx context.Context, ip string, checks []domains.DomainCheck) (bool, time.Duration) {
	return probe.New(probe.Options{Timeout: liveProbeTimeout}).LightCheck(ctx, ip, checks)
}

func defaultCheckIPv6(ctx context.Context, hostsActive bool) IPv6Status {
	return CheckIPv6Leak(ctx, hostsActive, nil, nil)
}

func defaultCheckUpdate(ctx context.Context, currentVersion string) (ReleaseInfo, bool, error) {
	return CheckLatestRelease(ctx, nil, LatestReleaseAPIURL, currentVersion)
}

// checkDirWritable verifies write access to an existing directory by creating
// and immediately removing a temporary probe file without leaving anything behind.
func checkDirWritable(dir string) bool {
	if dir == "" {
		return false
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	f, err := os.CreateTemp(dir, ".doctor-writecheck-*")
	if err != nil {
		return false
	}
	name := f.Name()
	closeErr := f.Close()
	removeErr := os.Remove(name)
	return closeErr == nil && removeErr == nil
}

// Run executes local diagnostics and runs the live connectivity probe, IPv6 leak
// check, and update check concurrently. It never modifies hosts, config, or
// leaves files behind on disk.
func Run(ctx context.Context, d Deps) Report {
	d = withDefaults(d)
	rep := Report{
		DataDir:        d.DataDir,
		CurrentVersion: d.CurrentVersion,
	}

	collectLocalChecks(ctx, d, &rep)

	liveIP := ""
	if rep.HostsStatus.Active {
		liveIP = rep.HostsStatus.IP
	}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		ok, ping := d.LightCheck(ctx, liveIP, domains.LightCheckDomains())
		rep.LiveChecked = true
		rep.LiveCheckedIP = liveIP
		rep.LiveOK = ok
		rep.LivePing = ping
	}()
	go func() {
		defer wg.Done()
		rep.IPv6 = d.CheckIPv6(ctx, rep.HostsStatus.Active)
	}()
	go func() {
		defer wg.Done()
		info, avail, err := d.CheckUpdate(ctx, d.CurrentVersion)
		if err != nil {
			rep.UpdateCheckErr = err.Error()
			return
		}
		rep.LatestVersion = info.TagName
		rep.ReleaseURL = info.HTMLURL
		rep.UpdateAvailable = avail
	}()
	wg.Wait()
	return rep
}

func collectLocalChecks(ctx context.Context, d Deps, rep *Report) {
	managed := d.ManagedHosts()
	if st, err := d.ReadStatus(d.HostsPath, d.DataDir); err == nil {
		rep.HostsStatus = st
	} else {
		rep.HostsStatus.HostsPath = d.HostsPath
		rep.HostsErr = err.Error()
	}
	if conflicts, err := d.FindConflicts(d.HostsPath, managed); err == nil {
		rep.Conflicts = conflicts
	} else {
		rep.ConflictsErr = err.Error()
	}
	rep.IsAdmin = d.IsAdmin()
	if d.AutostartQuery != nil {
		installed, err := d.AutostartQuery(ctx)
		rep.AutostartInstalled = installed
		if err != nil {
			rep.AutostartErr = err.Error()
		}
	} else {
		rep.AutostartInstalled = d.AutostartInstalled(ctx)
	}
	rep.SpotifyRunning = d.SpotifyRunning()
	if path, ok := d.FindSpotify(); ok {
		rep.SpotifyPath = path
	}
	rep.DataDirWritable = d.IsDirWritable(d.DataDir)
	if d.DataDir != "" {
		if ips, err := d.LoadIPs(filepath.Join(d.DataDir, ipsFileName)); err == nil {
			rep.SavedIPCount = len(ips)
		} else {
			rep.LoadIPsErr = err.Error()
		}
	}
}
