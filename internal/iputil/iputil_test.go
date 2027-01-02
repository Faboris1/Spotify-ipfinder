package iputil

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestIsPublicIPv4(t *testing.T) {
	tests := []struct {
		name string
		addr string
		want bool
	}{
		// Invalid / non-IPv4
		{name: "zero addr", addr: "", want: false},
		{name: "ipv6 loopback", addr: "::1", want: false},
		{name: "ipv6 public", addr: "2001:4860:4860::8888", want: false},
		{name: "ipv4-mapped ipv6 public", addr: "::ffff:1.1.1.1", want: false},
		{name: "ipv4-mapped ipv6 private", addr: "::ffff:10.0.0.1", want: false},

		// Non-public IPv4 ranges (boundaries)
		{name: "0.0.0.0/8 start", addr: "0.0.0.0", want: false},
		{name: "0.0.0.0/8 end", addr: "0.255.255.255", want: false},
		{name: "10.0.0.0/8 start", addr: "10.0.0.0", want: false},
		{name: "10.0.0.0/8 end", addr: "10.255.255.255", want: false},
		{name: "100.64.0.0/10 start", addr: "100.64.0.0", want: false},
		{name: "100.64.0.0/10 end", addr: "100.127.255.255", want: false},
		{name: "127.0.0.0/8 start", addr: "127.0.0.0", want: false},
		{name: "127.0.0.1 loopback", addr: "127.0.0.1", want: false},
		{name: "127.0.0.0/8 end", addr: "127.255.255.255", want: false},
		{name: "169.254.0.0/16 start", addr: "169.254.0.0", want: false},
		{name: "169.254.0.0/16 end", addr: "169.254.255.255", want: false},
		{name: "172.16.0.0/12 start", addr: "172.16.0.0", want: false},
		{name: "172.16.0.0/12 end", addr: "172.31.255.255", want: false},
		{name: "192.0.0.0/24 start", addr: "192.0.0.0", want: false},
		{name: "192.0.0.0/24 end", addr: "192.0.0.255", want: false},
		{name: "192.0.2.0/24 start", addr: "192.0.2.0", want: false},
		{name: "192.0.2.0/24 end", addr: "192.0.2.255", want: false},
		{name: "192.88.99.0/24 start (RFC 7526)", addr: "192.88.99.0", want: false},
		{name: "192.88.99.0/24 end (RFC 7526)", addr: "192.88.99.255", want: false},
		{name: "192.168.0.0/16 start", addr: "192.168.0.0", want: false},
		{name: "192.168.0.0/16 end", addr: "192.168.255.255", want: false},
		{name: "198.18.0.0/15 start", addr: "198.18.0.0", want: false},
		{name: "198.18.0.0/15 end", addr: "198.19.255.255", want: false},
		{name: "198.51.100.0/24 start", addr: "198.51.100.0", want: false},
		{name: "198.51.100.0/24 end", addr: "198.51.100.255", want: false},
		{name: "203.0.113.0/24 start", addr: "203.0.113.0", want: false},
		{name: "203.0.113.0/24 end", addr: "203.0.113.255", want: false},
		{name: "224.0.0.0/4 start", addr: "224.0.0.0", want: false},
		{name: "224.0.0.0/4 end", addr: "239.255.255.255", want: false},
		{name: "240.0.0.0/4 start", addr: "240.0.0.0", want: false},
		{name: "broadcast", addr: "255.255.255.255", want: false},

		// Public IPv4 (including neighbors of reserved ranges)
		{name: "1.0.0.0", addr: "1.0.0.0", want: true},
		{name: "1.1.1.1", addr: "1.1.1.1", want: true},
		{name: "8.8.8.8", addr: "8.8.8.8", want: true},
		{name: "9.255.255.255", addr: "9.255.255.255", want: true},
		{name: "11.0.0.0", addr: "11.0.0.0", want: true},
		{name: "100.63.255.255", addr: "100.63.255.255", want: true},
		{name: "100.128.0.0", addr: "100.128.0.0", want: true},
		{name: "126.255.255.255", addr: "126.255.255.255", want: true},
		{name: "128.0.0.0", addr: "128.0.0.0", want: true},
		{name: "169.253.255.255", addr: "169.253.255.255", want: true},
		{name: "169.255.0.0", addr: "169.255.0.0", want: true},
		{name: "172.15.255.255", addr: "172.15.255.255", want: true},
		{name: "172.32.0.0", addr: "172.32.0.0", want: true},
		{name: "192.0.1.1", addr: "192.0.1.1", want: true},
		{name: "192.0.3.1", addr: "192.0.3.1", want: true},
		{name: "192.167.255.255", addr: "192.167.255.255", want: true},
		{name: "192.169.0.0", addr: "192.169.0.0", want: true},
		{name: "198.17.255.255", addr: "198.17.255.255", want: true},
		{name: "198.20.0.0", addr: "198.20.0.0", want: true},
		{name: "198.51.99.255", addr: "198.51.99.255", want: true},
		{name: "198.51.101.0", addr: "198.51.101.0", want: true},
		{name: "203.0.112.255", addr: "203.0.112.255", want: true},
		{name: "203.0.114.0", addr: "203.0.114.0", want: true},
		{name: "223.255.255.255", addr: "223.255.255.255", want: true},
		{name: "35.186.224.25", addr: "35.186.224.25", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var addr netip.Addr
			if tt.addr != "" {
				var err error
				addr, err = netip.ParseAddr(tt.addr)
				if err != nil {
					t.Fatalf("ParseAddr(%q) failed: %v", tt.addr, err)
				}
			}
			got := IsPublicIPv4(addr)
			if got != tt.want {
				t.Errorf("IsPublicIPv4(%q) = %v; want %v", tt.addr, got, tt.want)
			}
		})
	}
}

func TestParseIPv4(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		wantOK bool
		want   string
	}{
		{name: "valid public", input: "8.8.8.8", wantOK: true, want: "8.8.8.8"},
		{name: "valid with whitespace", input: "  1.1.1.1\t", wantOK: true, want: "1.1.1.1"},
		{name: "valid private", input: "192.168.1.1", wantOK: true, want: "192.168.1.1"},
		{name: "ipv6 rejected", input: "2001:db8::1", wantOK: false},
		{name: "mapped ipv4 rejected", input: "::ffff:8.8.8.8", wantOK: false},
		{name: "invalid string", input: "not-an-ip", wantOK: false},
		{name: "empty", input: "   ", wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseIPv4(tt.input)
			if ok != tt.wantOK {
				t.Fatalf("ParseIPv4(%q) ok = %v; want %v", tt.input, ok, tt.wantOK)
			}
			if ok && got.String() != tt.want {
				t.Errorf("ParseIPv4(%q) = %s; want %s", tt.input, got, tt.want)
			}
		})
	}
}

func TestIsPublicIPv4MatchesRFC6890Prefixes(t *testing.T) {
	nonPublic := []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("224.0.0.0/4"),
		netip.MustParsePrefix("240.0.0.0/4"),
	}
	wantPublic := func(a netip.Addr) bool {
		for _, p := range nonPublic {
			if p.Contains(a) {
				return false
			}
		}
		return true
	}
	check := func(a netip.Addr) {
		if got, want := IsPublicIPv4(a), wantPublic(a); got != want {
			t.Errorf("IsPublicIPv4(%s) = %v; want %v", a, got, want)
		}
	}
	// Check every prefix start/end and +/- 1 neighbor, plus every first octet.
	for _, p := range nonPublic {
		start := p.Addr()
		check(start)
		if prev := start.Prev(); prev.Is4() {
			check(prev)
		}
		b := start.As4()
		bits := 32 - p.Bits()
		endVal := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]) | ((uint32(1) << bits) - 1)
		end := netip.AddrFrom4([4]byte{byte(endVal >> 24), byte(endVal >> 16), byte(endVal >> 8), byte(endVal)})
		check(end)
		if next := end.Next(); next.Is4() {
			check(next)
		}
	}
	for first := range 256 {
		check(netip.AddrFrom4([4]byte{byte(first), 1, 2, 3}))
	}
}

func TestParseIPv4Candidates(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{
			name:  "empty input",
			input: "",
			want:  nil,
		},
		{
			name: "spaces tabs comments deduplication filtering",
			input: `# header comment
1.1.1.1 spotify.com
  8.8.8.8` + "\t" + `open.spotify.com # inline comment
# 9.9.9.9 commented out
127.0.0.1 localhost
10.0.0.5 private.spotify.com
100.64.0.1 cgnat.spotify.com
172.16.0.1 rfc1918.spotify.com
192.168.1.10 lan.spotify.com
::1 ipv6.spotify.com
::ffff:4.4.4.4 mapped.spotify.com
1.1.1.1 duplicate.spotify.com
not-an-ip open.spotify.com
255.255.255.255 broadcast
35.186.224.25#nospace-comment
4.4.4.4
`,
			want: []string{"1.1.1.1", "8.8.8.8", "35.186.224.25", "4.4.4.4"},
		},
		{
			name:  "crlf line endings and no trailing newline",
			input: "1.1.1.1\topen.spotify.com\r\n8.8.4.4 api.spotify.com",
			want:  []string{"1.1.1.1", "8.8.4.4"},
		},
		{
			name:  "very long line exceeds default scanner buffer",
			input: "9.9.9.9 " + strings.Repeat("a", 128*1024) + "\n1.0.0.1 ok",
			want:  []string{"9.9.9.9", "1.0.0.1"},
		},
		{
			name:  "leading UTF-8 BOM stripped on line 1 only",
			input: "\xef\xbb\xbf1.1.1.1 open.spotify.com\n\xef\xbb\xbf8.8.8.8 line2\n9.9.9.9 ok\n",
			want:  []string{"1.1.1.1", "9.9.9.9"},
		},
		{
			name:  "double leading UTF-8 BOM strips only one",
			input: "\xef\xbb\xbf\xef\xbb\xbf1.1.1.1 open.spotify.com\n8.8.8.8 ok\n",
			want:  []string{"8.8.8.8"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseIPv4CandidatesErr(strings.NewReader(tt.input))
			if err != nil {
				t.Fatalf("ParseIPv4CandidatesErr() error = %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ParseIPv4CandidatesErr() = %v; want %v", got, tt.want)
			}
		})
	}

	t.Run("nil reader", func(t *testing.T) {
		got, err := ParseIPv4CandidatesErr(nil)
		if err != nil {
			t.Fatalf("ParseIPv4CandidatesErr(nil) error = %v", err)
		}
		if got != nil {
			t.Errorf("ParseIPv4CandidatesErr(nil) = %v; want nil", got)
		}
	})

	t.Run("unicode whitespace and strict ipv4 edge cases", func(t *testing.T) {
		input := "\u00a08.8.4.4\u2003ok\n01.2.3.4\n1.02.3.4\n256.1.1.1\n1.2.3.4.5\n1.2.3\n1.2.3.a\n0.0.0.0\n1.2.3.4\n"
		got, err := ParseIPv4CandidatesErr(strings.NewReader(input))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"8.8.4.4", "1.2.3.4"}
		if !slices.Equal(got, want) {
			t.Errorf("got = %v; want %v", got, want)
		}
	})

	t.Run("single oversized line exceeding 10 MB cap", func(t *testing.T) {
		r := &repeatReader{
			chunk:     []byte("a"),
			remaining: (10 << 20) + 100,
		}
		got, err := ParseIPv4CandidatesErr(r)
		if err == nil || got != nil {
			t.Fatalf("got=(%v, %v); want (nil, error)", got, err)
		}
	})
}

type errReader struct {
	prefix []byte
	sent   bool
	err    error
}

func (r *errReader) Read(p []byte) (int, error) {
	if !r.sent && len(r.prefix) > 0 {
		r.sent = true
		return copy(p, r.prefix), nil
	}
	return 0, r.err
}

type repeatReader struct {
	chunk     []byte
	remaining int64
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, nil
	}
	n := len(p)
	if int64(n) > r.remaining {
		n = int(r.remaining)
	}
	written := 0
	for written < n {
		c := copy(p[written:n], r.chunk)
		written += c
	}
	r.remaining -= int64(written)
	return written, nil
}

func TestParseIPv4CandidatesErr(t *testing.T) {
	t.Run("nil reader returns nil without error", func(t *testing.T) {
		got, err := ParseIPv4CandidatesErr(nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != nil {
			t.Errorf("got = %v; want nil", got)
		}
	})

	t.Run("strips single leading BOM on line 1", func(t *testing.T) {
		got, err := ParseIPv4CandidatesErr(strings.NewReader("\xef\xbb\xbf1.1.1.1\n8.8.8.8\n"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !slices.Equal(got, []string{"1.1.1.1", "8.8.8.8"}) {
			t.Errorf("got = %v; want [1.1.1.1 8.8.8.8]", got)
		}
	})

	t.Run("non-EOF read error is returned", func(t *testing.T) {
		boom := errors.New("disk read failure")
		got, err := ParseIPv4CandidatesErr(&errReader{
			prefix: []byte("1.1.1.1\n"),
			err:    boom,
		})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v; want %v", err, boom)
		}
		if got != nil {
			t.Errorf("got = %v; want nil on read error", got)
		}
	})

	t.Run("exceeding 10 MB cap returns error", func(t *testing.T) {
		r := &repeatReader{
			chunk:     []byte("# padding\n"),
			remaining: (10 << 20) + 1024,
		}
		got, err := ParseIPv4CandidatesErr(r)
		if err == nil {
			t.Fatal("expected error when input exceeds 10 MB cap, got nil")
		}
		if got != nil {
			t.Errorf("got = %v; want nil when cap exceeded", got)
		}
	})
}
