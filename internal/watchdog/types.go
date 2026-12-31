// Package watchdog coordinates background Spotify IP health checks, scans,
// hosts updates, config toggles, and UI snapshots.
package watchdog

import (
	"context"
	"net/http"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
)

// State represents the current high-level status of the watchdog service.
type State string

const (
	StateStarting   State = "starting"
	StateOK         State = "ok"
	StateSuspect    State = "suspect"
	StateOffline    State = "offline"
	StateScanning   State = "scanning"
	StateCooldown   State = "cooldown"
	StatePaused     State = "paused"
	StateNeedsApply State = "needs_apply"
	StateError      State = "error"
)

// PendingApply holds a verified working IP waiting for user confirmation or elevation.
type PendingApply struct {
	IP              string
	PassedDomains   []string
	DomainOverrides map[string]string
	PassedCount     int
	TotalDomains    int
	Latency         time.Duration
	FoundAt         time.Time
}

// Event records a single timestamped status event for display in the UI.
type Event struct {
	At      time.Time
	Level   string
	Message string
}

// Snapshot is an immutable, deep-copied view of the service state.
type Snapshot struct {
	State                State
	StatusText           string
	ActiveIP             string
	DomainCount          int
	HasCovers            bool
	LastPingMs           int
	PingHistory          []int
	NextCheckAt          time.Time
	Failures             int
	FailThreshold        int
	ManualPaused         bool
	WatchdogEnabled      bool
	AutoRestartSpotify   bool
	AutoUpdateCheck      bool
	NotificationsEnabled bool
	CoverFallbackIP      string
	IsAdmin              bool
	PendingApply         *PendingApply
	LastResults          []storage.ResultEntry
	Events               []Event
	LatestReleaseTag     string
	LatestReleaseURL     string
	UpdateCheckedAt      time.Time
}

// ScanSummary describes the outcome of a full scan or single-IP apply request.
type ScanSummary struct {
	Scanned      int
	Working      int
	BestIP       string
	BestPassed   int
	BestTotal    int
	BestPing     time.Duration
	HostsChanged bool
	Applied      bool
	Pending      bool
	NeedsAdmin   bool
	Busy         bool
	Message      string
	Results      []probe.IPResult
}

// UpdateInfo describes the result of checking for a newer application release.
type UpdateInfo struct {
	LatestTag  string
	ReleaseURL string
	Available  bool
}

// Prober abstracts network checks so the watchdog can be tested deterministically.
type Prober interface {
	LightCheck(ctx context.Context, ip string, checks []domains.DomainCheck) (bool, time.Duration)
	InternetAvailable(ctx context.Context, urls []string) bool
	CheckStage1(ctx context.Context, ips []string) ([]string, error)
	FullCheck(ctx context.Context, aliveIPs []string, checks []domains.DomainCheck) ([]probe.IPResult, error)
	CheckSingleIP(ctx context.Context, ip string, checks []domains.DomainCheck) (probe.IPResult, error)
}

// Deps supplies configuration and side-effecting dependencies for Service.
// Unset function fields fall back to production defaults except for optional
// elevated helpers, update checks, and callbacks.
type Deps struct {
	Config                       config.Config
	DataDir                      string
	ProtectedBackupDir           string
	RequireProtectedBackupDir    bool
	HostsPath                    string
	Prober                       Prober
	Now                          func() time.Time
	FetchOnlineIPs               func(ctx context.Context, urls []string, client *http.Client, conc int) ([]string, []string)
	FetchSmartCandidates         func(ctx context.Context, client *http.Client) ([]string, []string)
	FetchRegionalDomains         func(ctx context.Context, client *http.Client) []domains.DomainCheck
	LoadIPs                      func(path string) ([]string, error)
	SaveIPs                      func(path string, existing, working []string, prune bool) error
	WriteResults                 func(path string, at time.Time, entries []storage.ResultEntry, total, minPass int) error
	SaveResultsJSON              func(path string, snap storage.ResultsSnapshot) error
	LoadResultsJSON              func(path string) (storage.ResultsSnapshot, error)
	ReadStatus                   func(hostsPath, backupDir string) (hosts.Status, error)
	HostsAlreadyMatches          func(hostsPath, ip string, passedDomains, managedHosts []string) bool
	HostsAlreadyMatchesDomainIPs func(hostsPath, ip string, passedDomains []string, domainOverrides map[string]string, managedHosts []string) bool
	UpdateHosts                  func(hostsPath, backupDir, ip string, passed, managed []string, keep int, force bool) (bool, error)
	UpdateHostsDomainIPs         func(hostsPath, backupDir, ip string, passedDomains []string, domainOverrides map[string]string, managedHosts []string, keep int, force bool) (bool, error)
	RemoveManaged                func(hostsPath, backupDir string, managed []string) error
	RemoveManagedResult          func(hostsPath, backupDir string, managed []string) (bool, error)
	RestoreHosts                 func(hostsPath, backupPath string) error
	FlushDNS                     func(ctx context.Context) error
	RestartSpotify               func(ctx context.Context) error
	SpotifyRunning               func() bool
	IsAdmin                      func() bool
	ElevatedApply                func(ctx context.Context, ip string, passed, managed []string) (bool, error)
	ElevatedApplyDomainIPs       func(ctx context.Context, ip string, passed []string, domainOverrides map[string]string, managed []string) (bool, error)
	ElevatedRemove               func(ctx context.Context, managed []string) error
	ElevatedRestore              func(ctx context.Context) error
	CheckUpdate                  func(ctx context.Context) (UpdateInfo, error)
	SaveConfig                   func(path string, cfg config.Config) error
	ConfigCorrupt                bool
	OnUpdate                     func(Snapshot)
	OnNotify                     func(title, message string)
	OnEvent                      func(Event)
}
