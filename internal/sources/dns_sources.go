package sources

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	dnsPoolTimeout   = 3 * time.Second
	maxOSHostsBytes  = 1 << 20 // 1 MB cap for best-effort hosts pin check
	spotifyAPIHost   = "api.spotify.com"
	spotifyOpenHost  = "open.spotify.com"
	unixOSHostsPath  = "/etc/hosts"
	winDriversSubdir = "drivers"
)

var (
	smartDNSURLs = []string{
		"https://dns.comss.one/dns-query",
		"https://dns.astracat.ru/dns-query",
	}
	dnsPoolHosts = []string{
		"eu.geohide.ru",
		"us.geohide.ru",
		"geohide.ru",
	}
	directDNSURLs = []string{
		"https://dns.google/resolve",
		"https://cloudflare-dns.com/dns-query",
	}
	defaultLookup4       = net.DefaultResolver.LookupNetIP
	systemHostsPinnedIPs = func(hosts []string) map[string]struct{} {
		return readSystemHostsPinnedIPs(defaultOSHostsPath(), hosts)
	}
)

func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// FetchSmartCandidates resolves direct Spotify baseline IPs (for api.spotify.com
// and open.spotify.com, with system-DNS fallback), queries Smart DNS DoH endpoints
// (excluding baseline direct IPs), and resolves DNS pool hostnames concurrently.
// Returns deduplicated public IPv4s and best-effort warnings.
func FetchSmartCandidates(ctx context.Context, client *http.Client) (ips []string, warnings []string) {
	if err := ctx.Err(); err != nil {
		return nil, []string{sanitizeWarning(err.Error())}
	}
	strict := client == nil
	if strict {
		client = newDefaultClient()
		defer closeDefaultIdleConns(client)
	}
	baseline, baseWarns, smartRaw, poolIPs, poolWarns := runSmartFetchStages(ctx, client, strict)
	ctxErr := ctx.Err()
	smartIPs, smartWarns := filterSmartResults(ctxErr != nil, smartRaw, baseline)
	warnings = append(warnings, baseWarns...)
	warnings = append(warnings, smartWarns...)
	warnings = append(warnings, poolWarns...)
	if ctxErr != nil {
		warnings = append(warnings, sanitizeWarning(ctxErr.Error()))
	}
	seen := make(map[string]struct{}, len(smartIPs)+len(poolIPs))
	ips = appendUnique(ips, seen, smartIPs)
	ips = appendUnique(ips, seen, poolIPs)
	return ips, warnings
}

func runSmartFetchStages(
	ctx context.Context,
	client *http.Client,
	strict bool,
) (map[string]struct{}, []string, smartDoHRawResult, []string, []string) {
	var (
		baseline  map[string]struct{}
		baseWarns []string
		smartRaw  smartDoHRawResult
		poolIPs   []string
		poolWarns []string
		wg        sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		baseline, baseWarns = fetchBaselineIPs(ctx, client, strict)
	}()
	go func() {
		defer wg.Done()
		smartRaw = fetchSmartDoHRaw(ctx, client, strict)
	}()
	go func() {
		defer wg.Done()
		poolIPs, poolWarns = fetchDNSPoolIPs(ctx)
	}()
	wg.Wait()
	return baseline, baseWarns, smartRaw, poolIPs, poolWarns
}

type smartDoHRawResult struct {
	endpoints        []string
	epochs           []uint64
	hostsPerEndpoint int
	targets          []dohTarget
	perResult        [][]string
	perErr           []error
}

type dohTarget struct {
	endpoint string
	host     string
}

func buildDoHTargets(endpoints, hosts []string) []dohTarget {
	targets := make([]dohTarget, 0, len(endpoints)*len(hosts))
	for _, ep := range endpoints {
		for _, h := range hosts {
			targets = append(targets, dohTarget{endpoint: ep, host: h})
		}
	}
	return targets
}

func fetchBaselineIPs(ctx context.Context, client *http.Client, strict bool) (map[string]struct{}, []string) {
	hosts := []string{spotifyAPIHost, spotifyOpenHost}
	targets := buildDoHTargets(directDNSURLs, hosts)
	perURL := make([][]string, len(targets))
	perErr := make([]error, len(targets))
	var wg sync.WaitGroup
	for i, tgt := range targets {
		wg.Add(1)
		go func(idx int, t dohTarget) {
			defer wg.Done()
			perURL[idx], perErr[idx] = queryDoHJSON(ctx, client, t.endpoint, t.host, strict)
		}(i, tgt)
	}
	wg.Wait()

	ctxDone := ctx.Err() != nil
	baseline, warnings := collectBaselineResults(ctxDone, targets, perURL, perErr)
	if len(baseline) == 0 && !ctxDone {
		addSystemBaselineFallback(ctx, hosts, baseline)
	}
	return baseline, warnings
}

func collectBaselineResults(
	ctxDone bool,
	targets []dohTarget,
	perURL [][]string,
	perErr []error,
) (map[string]struct{}, []string) {
	baseline := make(map[string]struct{})
	var warnings []string
	for i, err := range perErr {
		if err != nil {
			if ctxDone && isContextErr(err) {
				continue
			}
			warnings = append(warnings, sanitizeWarning(fmt.Sprintf("direct DNS %s (%s): %v", redactURL(targets[i].endpoint), targets[i].host, err)))
			continue
		}
		for _, ip := range perURL[i] {
			baseline[ip] = struct{}{}
		}
	}
	return baseline, warnings
}

// addSystemBaselineFallback falls back to OS DNS resolution when DoH baseline
// queries fail, excluding any public IPv4 pinned to the target hosts in the OS
// hosts file so an active proxy entry never poisons the baseline set.
func addSystemBaselineFallback(ctx context.Context, hosts []string, baseline map[string]struct{}) {
	pinned := systemHostsPinnedIPs(hosts)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, h := range hosts {
		wg.Add(1)
		go func(host string) {
			defer wg.Done()
			fbCtx, cancel := context.WithTimeout(ctx, dnsPoolTimeout)
			defer cancel()
			found, err := lookupPublicIPv4(fbCtx, host)
			if err != nil {
				return
			}
			mu.Lock()
			for _, ip := range found {
				if _, isPinned := pinned[ip]; isPinned {
					continue
				}
				baseline[ip] = struct{}{}
			}
			mu.Unlock()
		}(h)
	}
	wg.Wait()
}

func defaultOSHostsPath() string {
	if runtime.GOOS == "windows" {
		sysDir := winutil.ResolveSystemDir(nil, os.Getenv("SystemRoot"))
		return filepath.Join(sysDir, winDriversSubdir, "etc", "hosts")
	}
	return unixOSHostsPath
}

func readSystemHostsPinnedIPs(hostsPath string, targetHosts []string) map[string]struct{} {
	if hostsPath == "" || len(targetHosts) == 0 {
		return nil
	}
	f, err := os.Open(hostsPath)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	return parsePinnedHostsIPs(io.LimitReader(f, maxOSHostsBytes), targetHosts)
}

func parsePinnedHostsIPs(r io.Reader, targetHosts []string) map[string]struct{} {
	var pinned map[string]struct{}
	sc := bufio.NewScanner(r)
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			line = strings.TrimPrefix(line, utf8BOM)
			first = false
		}
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || !containsAnyHostFold(fields[1:], targetHosts) {
			continue
		}
		addr, ok := iputil.ParseIPv4(fields[0])
		if !ok || !iputil.IsPublicIPv4(addr) {
			continue
		}
		if pinned == nil {
			pinned = make(map[string]struct{})
		}
		pinned[addr.String()] = struct{}{}
	}
	return pinned
}

func containsAnyHostFold(fields, targets []string) bool {
	for _, f := range fields {
		f = strings.TrimSuffix(f, ".")
		for _, want := range targets {
			if strings.EqualFold(f, want) {
				return true
			}
		}
	}
	return false
}

func fetchSmartDoHRaw(ctx context.Context, client *http.Client, strict bool) smartDoHRawResult {
	hosts := []string{spotifyAPIHost, spotifyOpenHost}
	now := smartDNSNow()
	active := make([]string, 0, len(smartDNSURLs))
	epochs := make([]uint64, 0, len(smartDNSURLs))
	for _, ep := range smartDNSURLs {
		epoch, open := snapshotSmartEndpoint(ep, now)
		if open {
			continue
		}
		active = append(active, ep)
		epochs = append(epochs, epoch)
	}
	targets := buildDoHTargets(active, hosts)
	perResult := make([][]string, len(targets))
	perErr := make([]error, len(targets))

	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func(idx int, tgt dohTarget) {
			defer wg.Done()
			perResult[idx], perErr[idx] = queryDoHWire(ctx, client, tgt.endpoint, tgt.host, strict)
		}(i, t)
	}
	wg.Wait()
	return smartDoHRawResult{
		endpoints:        active,
		epochs:           epochs,
		hostsPerEndpoint: len(hosts),
		targets:          targets,
		perResult:        perResult,
		perErr:           perErr,
	}
}

func filterSmartResults(ctxDone bool, raw smartDoHRawResult, baseline map[string]struct{}) ([]string, []string) {
	if raw.hostsPerEndpoint <= 0 {
		return nil, nil
	}
	var ips, warnings []string
	seen := make(map[string]struct{})
	now := smartDNSNow()
	for epIdx, ep := range raw.endpoints {
		start := epIdx * raw.hostsPerEndpoint
		end := min(start+raw.hostsPerEndpoint, len(raw.targets))
		var epoch uint64
		if epIdx < len(raw.epochs) {
			epoch = raw.epochs[epIdx]
		}
		epIPs, epWarns := processSmartEndpoint(ctxDone, ep, epoch, raw.targets[start:end], raw.perResult[start:end], raw.perErr[start:end], baseline, seen, now)
		ips = append(ips, epIPs...)
		warnings = append(warnings, epWarns...)
	}
	return ips, warnings
}

func processSmartEndpoint(
	ctxDone bool, ep string, epoch uint64,
	targets []dohTarget, perResult [][]string, perErr []error,
	baseline, seen map[string]struct{}, now time.Time,
) ([]string, []string) {
	var ips, warnings []string
	var firstErr error
	succeeded := 0
	for i, err := range perErr {
		if err != nil {
			if !(ctxDone && isContextErr(err)) && firstErr == nil {
				firstErr = err
			}
			continue
		}
		succeeded++
		ips = appendNonBaselineUnique(ips, perResult[i], baseline, seen)
	}
	if ctxDone {
		return ips, warnings
	}
	if succeeded > 0 {
		recordSmartEndpointSuccess(ep)
		return ips, collectSmartPartialWarnings(ep, targets, perErr)
	}
	if firstErr != nil {
		cd := recordSmartEndpointFailure(ep, epoch, now)
		warnings = append(warnings, sanitizeWarning(fmt.Sprintf("smart DNS %s unavailable (cooldown %s): %v", redactURL(ep), formatCooldown(cd), firstErr)))
	}
	return ips, warnings
}

func collectSmartPartialWarnings(ep string, targets []dohTarget, perErr []error) []string {
	var warnings []string
	for i, err := range perErr {
		if err != nil {
			warnings = append(warnings, sanitizeWarning(fmt.Sprintf("smart DNS %s (%s): %v", redactURL(ep), targets[i].host, err)))
		}
	}
	return warnings
}

func appendNonBaselineUnique(dst, candidates []string, baseline, seen map[string]struct{}) []string {
	for _, ip := range candidates {
		if _, isBase := baseline[ip]; isBase {
			continue
		}
		if _, dup := seen[ip]; dup {
			continue
		}
		seen[ip] = struct{}{}
		dst = append(dst, ip)
	}
	return dst
}

func fetchDNSPoolIPs(ctx context.Context) ([]string, []string) {
	perHost := make([][]string, len(dnsPoolHosts))
	perErr := make([]error, len(dnsPoolHosts))
	var wg sync.WaitGroup
	for i, host := range dnsPoolHosts {
		wg.Add(1)
		go func(idx int, h string) {
			defer wg.Done()
			poolCtx, cancel := context.WithTimeout(ctx, dnsPoolTimeout)
			defer cancel()
			perHost[idx], perErr[idx] = lookupPublicIPv4(poolCtx, h)
		}(i, host)
	}
	wg.Wait()

	ctxDone := ctx.Err() != nil
	var ips []string
	var warnings []string
	seen := make(map[string]struct{})
	for i, err := range perErr {
		if err != nil {
			if ctxDone && isContextErr(err) {
				continue
			}
			warnings = append(warnings, sanitizeWarning(fmt.Sprintf("DNS pool %s: %v", dnsPoolHosts[i], err)))
			continue
		}
		ips = appendUnique(ips, seen, perHost[i])
	}
	return ips, warnings
}

func lookupPublicIPv4(ctx context.Context, host string) ([]string, error) {
	addrs, err := defaultLookup4(ctx, "ip4", host)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range addrs {
		u := a.Unmap()
		if iputil.IsPublicIPv4(u) {
			out = append(out, u.String())
		}
	}
	return out, nil
}

func appendUnique(dst []string, seen map[string]struct{}, items []string) []string {
	for _, item := range items {
		if _, dup := seen[item]; dup {
			continue
		}
		seen[item] = struct{}{}
		dst = append(dst, item)
	}
	return dst
}
