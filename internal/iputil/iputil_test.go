package iputil

import (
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
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseIPv4Candidates(strings.NewReader(tt.input))
			if !slices.Equal(got, tt.want) {
				t.Errorf("ParseIPv4Candidates() = %v; want %v", got, tt.want)
			}
		})
	}

	t.Run("nil reader", func(t *testing.T) {
		got := ParseIPv4Candidates(nil)
		if got != nil {
			t.Errorf("ParseIPv4Candidates(nil) = %v; want nil", got)
		}
	})
}
