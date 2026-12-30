package sources

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

const (
	smartDNSTimeout    = 4 * time.Second
	dnsPoolTimeout     = 3 * time.Second
	maxDoHBodyBytes    = 64 << 10 // 64 KB
	dohWireContentType = "application/dns-message"
	dohJSONContentType = "application/dns-json"
	dnsHeaderSize      = 12
	dnsTypeA           = 1
	dnsClassIN         = 1
	dnsFlagResponse    = 0x80
	dnsRCodeMask       = 0x0f
	dnsMaxNameSteps    = 128
	dnsMaxWireNameLen  = 255
	dnsMaxLabelLen     = 63
	spotifyAPIHost     = "api.spotify.com"
	spotifyOpenHost    = "open.spotify.com"
)

var (
	defaultSmartDNSURLs = []string{
		"https://dns.comss.one/dns-query",
		"https://dns.astracat.ru/dns-query",
	}
	defaultDNSPoolHosts = []string{
		"eu.geohide.ru",
		"us.geohide.ru",
		"geohide.ru",
	}
	defaultDirectDNSURLs = []string{
		"https://dns.google/resolve",
		"https://cloudflare-dns.com/dns-query",
	}

	smartDNSURLs   = defaultSmartDNSURLs
	dnsPoolHosts   = defaultDNSPoolHosts
	directDNSURLs  = defaultDirectDNSURLs
	defaultLookup4 = net.DefaultResolver.LookupNetIP
)

// DefaultSmartDNSURLs returns a copy of the default Smart DNS DoH endpoints.
func DefaultSmartDNSURLs() []string {
	return slices.Clone(defaultSmartDNSURLs)
}

// DefaultDNSPoolHosts returns a copy of the default DNS pool proxy hostnames.
func DefaultDNSPoolHosts() []string {
	return slices.Clone(defaultDNSPoolHosts)
}

// DefaultDirectDNSURLs returns a copy of the default direct JSON DoH endpoints.
func DefaultDirectDNSURLs() []string {
	return slices.Clone(defaultDirectDNSURLs)
}

// FetchSmartCandidates resolves direct Spotify baseline IPs, queries Smart DNS
// DoH endpoints in parallel (excluding baseline direct IPs), and resolves DNS
// pool hostnames. Returns deduplicated public IPv4s and best-effort warnings.
func FetchSmartCandidates(ctx context.Context, client *http.Client) (ips []string, warnings []string) {
	if err := ctx.Err(); err != nil {
		return nil, []string{sanitizeWarning(err.Error())}
	}
	strict := client == nil
	if strict {
		client = newDefaultClient()
	}

	baseline, baseWarns := fetchBaselineIPs(ctx, client, strict)
	warnings = append(warnings, baseWarns...)

	smartIPs, smartWarns := fetchSmartDoHIPs(ctx, client, strict, baseline)
	warnings = append(warnings, smartWarns...)

	poolIPs, poolWarns := fetchDNSPoolIPs(ctx)
	warnings = append(warnings, poolWarns...)

	seen := make(map[string]struct{}, len(smartIPs)+len(poolIPs))
	ips = appendUnique(ips, seen, smartIPs)
	ips = appendUnique(ips, seen, poolIPs)
	return ips, warnings
}

// FetchDirectCoverIPs returns deduplicated direct public IPv4s for domain
// obtained from direct JSON DoH endpoints and system DNS with bounded timeouts.
func FetchDirectCoverIPs(ctx context.Context, client *http.Client, domain string) []string {
	domain = strings.TrimSuffix(strings.TrimSpace(domain), ".")
	if domain == "" || ctx.Err() != nil {
		return nil
	}
	if _, err := buildDNSQueryA(domain); err != nil {
		return nil
	}
	strict := client == nil
	if strict {
		client = newDefaultClient()
	}

	reqCtx, cancel := context.WithTimeout(ctx, dnsPoolTimeout)
	defer cancel()

	perURL := make([][]string, len(directDNSURLs)+1)
	var wg sync.WaitGroup
	for i, ep := range directDNSURLs {
		wg.Add(1)
		go func(idx int, endpoint string) {
			defer wg.Done()
			if found, err := queryDoHJSON(reqCtx, client, endpoint, domain, strict); err == nil {
				perURL[idx] = found
			}
		}(i, ep)
	}
	wg.Add(1)
	go func(idx int) {
		defer wg.Done()
		perURL[idx], _ = lookupPublicIPv4(reqCtx, domain)
	}(len(directDNSURLs))
	wg.Wait()

	var out []string
	seen := make(map[string]struct{})
	for _, list := range perURL {
		out = appendUnique(out, seen, list)
	}
	return out
}

func fetchBaselineIPs(ctx context.Context, client *http.Client, strict bool) (map[string]struct{}, []string) {
	perURL := make([][]string, len(directDNSURLs))
	perErr := make([]error, len(directDNSURLs))
	var wg sync.WaitGroup
	for i, ep := range directDNSURLs {
		wg.Add(1)
		go func(idx int, endpoint string) {
			defer wg.Done()
			perURL[idx], perErr[idx] = queryDoHJSON(ctx, client, endpoint, spotifyAPIHost, strict)
		}(i, ep)
	}
	wg.Wait()

	baseline := make(map[string]struct{})
	var warnings []string
	for i, err := range perErr {
		if err != nil {
			warnings = append(warnings, sanitizeWarning(fmt.Sprintf("direct DNS %s: %v", directDNSURLs[i], err)))
			continue
		}
		for _, ip := range perURL[i] {
			baseline[ip] = struct{}{}
		}
	}
	return baseline, warnings
}

type dohTarget struct {
	endpoint string
	host     string
}

func fetchSmartDoHIPs(ctx context.Context, client *http.Client, strict bool, baseline map[string]struct{}) ([]string, []string) {
	hosts := []string{spotifyAPIHost, spotifyOpenHost}
	targets := make([]dohTarget, 0, len(smartDNSURLs)*len(hosts))
	for _, ep := range smartDNSURLs {
		for _, h := range hosts {
			targets = append(targets, dohTarget{endpoint: ep, host: h})
		}
	}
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

	return filterSmartResults(targets, perResult, perErr, baseline)
}

func filterSmartResults(targets []dohTarget, perResult [][]string, perErr []error, baseline map[string]struct{}) ([]string, []string) {
	var ips []string
	var warnings []string
	seen := make(map[string]struct{})
	for i, err := range perErr {
		if err != nil {
			warnings = append(warnings, sanitizeWarning(fmt.Sprintf("smart DNS %s (%s): %v", targets[i].endpoint, targets[i].host, err)))
			continue
		}
		for _, ip := range perResult[i] {
			if _, isBase := baseline[ip]; isBase {
				continue
			}
			if _, dup := seen[ip]; dup {
				continue
			}
			seen[ip] = struct{}{}
			ips = append(ips, ip)
		}
	}
	return ips, warnings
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

	var ips []string
	var warnings []string
	seen := make(map[string]struct{})
	for i, err := range perErr {
		if err != nil {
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

func queryDoHWire(ctx context.Context, client *http.Client, endpoint, host string, strict bool) ([]string, error) {
	if strict {
		if err := validateSourceURL(endpoint); err != nil {
			return nil, err
		}
	}
	wireQuery, err := buildDNSQueryA(host)
	if err != nil {
		return nil, err
	}
	reqURL, err := appendQueryParam(endpoint, "dns", base64.RawURLEncoding.EncodeToString(wireQuery))
	if err != nil {
		return nil, err
	}
	body, err := doDoHGet(ctx, client, reqURL, dohWireContentType)
	if err != nil {
		return nil, err
	}
	addrs, err := parseDNSResponseA(body)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.String())
	}
	return out, nil
}

type dohJSONResponse struct {
	Status int             `json:"Status"`
	Answer []dohJSONAnswer `json:"Answer"`
}

type dohJSONAnswer struct {
	Type int    `json:"type"`
	Data string `json:"data"`
}

func queryDoHJSON(ctx context.Context, client *http.Client, endpoint, host string, strict bool) ([]string, error) {
	if strict {
		if err := validateSourceURL(endpoint); err != nil {
			return nil, err
		}
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid DoH URL: %w", err)
	}
	q := u.Query()
	q.Set("name", host)
	q.Set("type", "A")
	u.RawQuery = q.Encode()

	body, err := doDoHGet(ctx, client, u.String(), dohJSONContentType)
	if err != nil {
		return nil, err
	}
	var parsed dohJSONResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("parse DoH JSON: %w", err)
	}
	if parsed.Status != 0 {
		return nil, fmt.Errorf("DNS status %d", parsed.Status)
	}
	return extractPublicJSONIPv4s(parsed.Answer), nil
}

func extractPublicJSONIPv4s(answers []dohJSONAnswer) []string {
	var out []string
	for _, ans := range answers {
		if ans.Type != dnsTypeA {
			continue
		}
		addr, ok := iputil.ParseIPv4(ans.Data)
		if ok && iputil.IsPublicIPv4(addr) {
			out = append(out, addr.String())
		}
	}
	return out
}

func appendQueryParam(rawURL, key, value string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid DoH URL: %w", err)
	}
	q := u.Query()
	q.Set(key, value)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func doDoHGet(ctx context.Context, client *http.Client, reqURL, accept string) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, smartDNSTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Accept", accept)

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorDrainBytes))
		return nil, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDoHBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if len(body) > maxDoHBodyBytes {
		return nil, fmt.Errorf("response exceeded %d bytes", maxDoHBodyBytes)
	}
	return body, nil
}

func buildDNSQueryA(host string) ([]byte, error) {
	h := strings.TrimSuffix(strings.TrimSpace(host), ".")
	if h == "" {
		return nil, errors.New("empty DNS hostname")
	}
	labels := strings.Split(h, ".")
	wireLen := dnsHeaderSize + 1 + 4 // header + root zero byte + QTYPE + QCLASS
	for _, label := range labels {
		if len(label) == 0 || len(label) > dnsMaxLabelLen {
			return nil, fmt.Errorf("invalid DNS label %q", label)
		}
		wireLen += 1 + len(label)
	}
	if wireLen-dnsHeaderSize-4 > dnsMaxWireNameLen {
		return nil, errors.New("DNS name exceeds 255 bytes")
	}
	buf := make([]byte, dnsHeaderSize, wireLen)
	buf[2] = 0x01 // RD = 1
	binary.BigEndian.PutUint16(buf[4:6], 1)
	for _, label := range labels {
		buf = append(buf, byte(len(label)))
		buf = append(buf, label...)
	}
	buf = append(buf, 0x00, 0x00, dnsTypeA, 0x00, dnsClassIN)
	return buf, nil
}

func parseDNSResponseA(wire []byte) ([]netip.Addr, error) {
	if len(wire) < dnsHeaderSize {
		return nil, errors.New("DNS response shorter than header")
	}
	if wire[2]&dnsFlagResponse == 0 {
		return nil, errors.New("DNS packet is not a response")
	}
	if rcode := wire[3] & dnsRCodeMask; rcode != 0 {
		return nil, fmt.Errorf("DNS error rcode %d", rcode)
	}
	qdCount := int(binary.BigEndian.Uint16(wire[4:6]))
	anCount := int(binary.BigEndian.Uint16(wire[6:8]))

	off, err := skipDNSQuestions(wire, dnsHeaderSize, qdCount)
	if err != nil {
		return nil, err
	}
	return readDNSAnswersA(wire, off, anCount)
}

func skipDNSQuestions(wire []byte, off, count int) (int, error) {
	var err error
	for range count {
		off, err = skipDNSName(wire, off)
		if err != nil {
			return 0, err
		}
		if off+4 > len(wire) {
			return 0, errors.New("truncated DNS question")
		}
		off += 4
	}
	return off, nil
}

func readDNSAnswersA(wire []byte, off, count int) ([]netip.Addr, error) {
	var out []netip.Addr
	var err error
	for range count {
		off, err = skipDNSName(wire, off)
		if err != nil {
			return nil, err
		}
		if off+10 > len(wire) {
			return nil, errors.New("truncated DNS answer header")
		}
		rrType := binary.BigEndian.Uint16(wire[off : off+2])
		rrClass := binary.BigEndian.Uint16(wire[off+2 : off+4])
		rdLen := int(binary.BigEndian.Uint16(wire[off+8 : off+10]))
		off += 10
		if off+rdLen > len(wire) {
			return nil, errors.New("truncated DNS answer rdata")
		}
		if rrType == dnsTypeA && rrClass == dnsClassIN && rdLen == 4 {
			var b [4]byte
			copy(b[:], wire[off:off+4])
			addr := netip.AddrFrom4(b)
			if iputil.IsPublicIPv4(addr) {
				out = append(out, addr)
			}
		}
		off += rdLen
	}
	return out, nil
}

func skipDNSName(wire []byte, off int) (int, error) {
	for range dnsMaxNameSteps {
		if off >= len(wire) {
			return 0, errors.New("truncated DNS name")
		}
		b := wire[off]
		if b == 0 {
			return off + 1, nil
		}
		if b&0xc0 == 0xc0 {
			if off+2 > len(wire) {
				return 0, errors.New("truncated DNS compression pointer")
			}
			return off + 2, nil
		}
		if b&0xc0 != 0 {
			return 0, fmt.Errorf("invalid DNS label length byte 0x%02x", b)
		}
		next := off + 1 + int(b)
		if next > len(wire) {
			return 0, errors.New("truncated DNS label")
		}
		off = next
	}
	return 0, errors.New("DNS name exceeds maximum label steps")
}
