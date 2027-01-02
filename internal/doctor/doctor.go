package doctor

import (
	"context"
	"errors"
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
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

var checkNoSymlinkAncestors = winutil.CheckNoSymlinkAncestors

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
	HostsPath               string
	DataDir                 string
	CurrentVersion          string
	ReadStatus              func(hostsPath, backupDir string) (hosts.Status, error)
	FindConflicts           func(hostsPath string, managedHosts []string) ([]hosts.Conflict, error)
	LightCheck              func(ctx context.Context, ip string, checks []domains.DomainCheck) (bool, time.Duration)
	LightCheckWithOverrides func(ctx context.Context, ip string, checks []domains.DomainCheck, overrides map[string]string) (bool, time.Duration)
	CheckIPv6               func(ctx context.Context, hostsActive bool) IPv6Status
	IsAdmin                 func() bool
	AutostartInstalled      func(ctx context.Context) bool
	AutostartQuery          func(ctx context.Context) (bool, error)
	SpotifyRunning          func() bool
	FindSpotify             func() (string, bool)
	IsDirWritable           func(dir string) bool
	LoadIPs                 func(path string) ([]string, error)
	CheckUpdate             func(ctx context.Context, currentVersion string) (ReleaseInfo, bool, error)
	ManagedHosts            func() []string
}

func withDefaults(d Deps) Deps {
	d = withLocalDefaults(d)
	return withNetworkDefaults(d)
}

func withLocalDefaults(d Deps) Deps {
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
	if d.IsAdmin == nil {
		d.IsAdmin = elevate.IsAdmin
	}
	if d.AutostartQuery == nil && d.AutostartInstalled == nil {
		d.AutostartQuery = autostart.QueryInstalled
		d.AutostartInstalled = autostart.IsInstalled
	} else if d.AutostartInstalled == nil {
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
	return d
}

func withNetworkDefaults(d Deps) Deps {
	if d.LightCheck == nil && d.LightCheckWithOverrides == nil {
		d.LightCheckWithOverrides = defaultLightCheckWithOverrides
		d.LightCheck = defaultLightCheck
	}
	if d.CheckIPv6 == nil {
		d.CheckIPv6 = defaultCheckIPv6
	}
	if d.CheckUpdate == nil {
		d.CheckUpdate = defaultCheckUpdate
	}
	return d
}

func defaultLightCheck(ctx context.Context, ip string, checks []domains.DomainCheck) (bool, time.Duration) {
	return probe.New(probe.Options{Timeout: liveProbeTimeout}).LightCheck(ctx, ip, checks)
}

func defaultLightCheckWithOverrides(ctx context.Context, ip string, checks []domains.DomainCheck, overrides map[string]string) (bool, time.Duration) {
	return probe.New(probe.Options{Timeout: liveProbeTimeout}).LightCheckWithOverrides(ctx, ip, checks, overrides)
}

func defaultCheckIPv6(ctx context.Context, hostsActive bool) IPv6Status {
	return CheckIPv6Leak(ctx, hostsActive, nil, nil)
}

func defaultCheckUpdate(ctx context.Context, currentVersion string) (ReleaseInfo, bool, error) {
	if err := ctx.Err(); err != nil {
		return ReleaseInfo{}, false, err
	}
	checker := updater.NewReleaseChecker()
	defer checker.Close()
	asset, avail, err := checker.CheckLatest(ctx, currentVersion)
	if err != nil {
		return ReleaseInfo{}, false, err
	}
	return ReleaseInfo{TagName: asset.Tag, HTMLURL: asset.ReleaseURL}, avail, nil
}

// checkDirWritable verifies write access to dir (or its immediate parent when
// dir does not yet exist on a fresh install) by creating and immediately
// removing a temporary probe file without leaving anything behind.
func checkDirWritable(dir string) bool {
	if dir == "" {
		return false
	}
	probeDir, ok := resolveWritableProbeDir(dir)
	if !ok {
		return false
	}
	f, err := os.CreateTemp(probeDir, ".doctor-writecheck-*")
	if err != nil {
		return false
	}
	name := f.Name()
	closeErr := f.Close()
	removeErr := removeWithRetry(name)
	return closeErr == nil && removeErr == nil
}

func removeWithRetry(path string) error {
	var err error
	for i := range 5 {
		err = os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if i < 4 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	return err
}

func resolveWritableProbeDir(dir string) (string, bool) {
	clean := filepath.Clean(dir)
	if err := checkNoSymlinkAncestors(clean); err != nil {
		return "", false
	}
	info, err := os.Lstat(clean)
	if err == nil {
		return clean, info.Mode()&os.ModeSymlink == 0 && info.IsDir()
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	parent := filepath.Dir(clean)
	if parent == clean {
		return "", false
	}
	pinfo, perr := os.Lstat(parent)
	if perr != nil || pinfo.Mode()&os.ModeSymlink != 0 || !pinfo.IsDir() {
		return "", false
	}
	return parent, true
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
	runAsyncChecks(ctx, d, &rep)
	return rep
}

func runAsyncChecks(ctx context.Context, d Deps, rep *Report) {
	liveIP := ""
	var overrides map[string]string
	if rep.HostsStatus.Active {
		liveIP = rep.HostsStatus.IP
		overrides = rep.HostsStatus.DomainIPs
	}
	hostsActive := rep.HostsStatus.Active

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		runLiveCheck(ctx, d, liveIP, overrides, rep)
	}()
	go func() {
		defer wg.Done()
		rep.IPv6 = d.CheckIPv6(ctx, hostsActive)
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
}

func runLiveCheck(ctx context.Context, d Deps, liveIP string, overrides map[string]string, rep *Report) {
	if ctx.Err() != nil {
		return
	}
	var (
		ok   bool
		ping time.Duration
	)
	if d.LightCheckWithOverrides != nil {
		ok, ping = d.LightCheckWithOverrides(ctx, liveIP, domains.LightCheckDomains(), overrides)
	} else {
		ok, ping = d.LightCheck(ctx, liveIP, domains.LightCheckDomains())
	}
	if ctx.Err() != nil {
		return
	}
	rep.LiveChecked = true
	rep.LiveCheckedIP = liveIP
	rep.LiveOK = ok
	rep.LivePing = ping
}

var isProcessElevated = winutil.IsElevated

func statusBackupDir(dataDir string, isAdmin bool) string {
	if isAdmin && isProcessElevated() {
		if prot := hosts.ProtectedBackupDir(); prot != "" {
			return prot
		}
	}
	return dataDir
}

func collectLocalChecks(ctx context.Context, d Deps, rep *Report) {
	managed := d.ManagedHosts()
	rep.IsAdmin = d.IsAdmin()
	if st, err := d.ReadStatus(d.HostsPath, statusBackupDir(d.DataDir, rep.IsAdmin)); err == nil {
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
