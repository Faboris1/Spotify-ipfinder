package sources

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

const (
	smartDNSTimeout    = 4 * time.Second
	maxDoHBodyBytes    = 64 << 10 // 64 KB
	dohWireContentType = "application/dns-message"
	dohJSONContentType = "application/dns-json"
	dnsHeaderSize      = 12
	dnsTypeA           = 1
	dnsClassIN         = 1
	dnsFlagResponse    = 0x80
	dnsFlagTruncated   = 0x02
	dnsRCodeMask       = 0x0f
	dnsMaxNameSteps    = 128
	dnsMaxWireNameLen  = 255
	dnsMaxLabelLen     = 63
)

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
	reqURL, err := appendQueryParams(endpoint, "name", host, "type", "A")
	if err != nil {
		return nil, err
	}
	body, err := doDoHGet(ctx, client, reqURL, dohJSONContentType)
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
	return appendQueryParams(rawURL, key, value)
}

func appendQueryParams(rawURL string, pairs ...string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid DoH URL: %w", err)
	}
	q := u.Query()
	for i := 0; i+1 < len(pairs); i += 2 {
		q.Set(pairs[i], pairs[i+1])
	}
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
		return nil, fmt.Errorf("fetch: %w", sanitizeURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorDrainBytes))
		return nil, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}
	if accept == dohWireContentType {
		if err := validateDoHWireContentType(resp.Header.Get("Content-Type")); err != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorDrainBytes))
			return nil, err
		}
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

func validateDoHWireContentType(raw string) error {
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil || !strings.EqualFold(mediaType, dohWireContentType) {
		return fmt.Errorf("unexpected DoH Content-Type %q", raw)
	}
	return nil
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
	if wire[2]&dnsFlagTruncated != 0 {
		return nil, errors.New("DNS response is truncated")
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
