package probe

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
)

const maxGeoBlockBodyBytes = 64 << 10 // 64 KB for geo-block detection

var (
	geoBlockMarkers = [][]byte{
		[]byte("not available in your country"),
		[]byte("/unavailable"),
		[]byte("/geoblock"),
	}

	geoBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, maxGeoBlockBodyBytes)
			return &b
		},
	}

	gzipReaderPool sync.Pool
	emptyBytesRdr  bytes.Reader
)

func evaluateResponse(resp *http.Response, check domains.DomainCheck) bool {
	if !slices.Contains(check.ExpectedCodes, resp.StatusCode) {
		return false
	}
	if !check.CheckGeoBlock {
		return true
	}
	if isGeoBlocked(resp.Header.Get("Location"), nil) {
		return false
	}
	bufPtr := geoBufPool.Get().(*[]byte)
	defer geoBufPool.Put(bufPtr)
	n, err := readGeoBlockBodyInto(resp, *bufPtr)
	return err == nil && !isGeoBlocked("", (*bufPtr)[:n])
}

func readGeoBlockBodyInto(resp *http.Response, buf []byte) (int, error) {
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	switch enc {
	case "", "identity":
		return readBoundedInto(resp.Body, buf)
	case "gzip":
		return readGzipBodyInto(resp.Body, buf)
	default:
		return 0, fmt.Errorf("unsupported content-encoding %q", enc)
	}
}

func readGzipBodyInto(body io.Reader, buf []byte) (int, error) {
	limited := io.LimitReader(body, int64(len(buf))*2)
	gr, err := acquireGzipReader(limited)
	if errors.Is(err, io.EOF) {
		releaseGzipReader(gr)
		return 0, nil
	}
	if err != nil {
		releaseGzipReader(gr)
		return 0, err
	}
	defer func() {
		_ = gr.Close()
		releaseGzipReader(gr)
	}()
	return readBoundedInto(gr, buf)
}

func acquireGzipReader(r io.Reader) (*gzip.Reader, error) {
	if v := gzipReaderPool.Get(); v != nil {
		gr := v.(*gzip.Reader)
		err := gr.Reset(r)
		return gr, err
	}
	return gzip.NewReader(r)
}

func releaseGzipReader(gr *gzip.Reader) {
	if gr == nil {
		return
	}
	// Detach caller's response body before returning to the pool.
	_ = gr.Reset(&emptyBytesRdr)
	gzipReaderPool.Put(gr)
}

func readBoundedInto(src io.Reader, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, readErr := src.Read(buf[total:])
		total += n
		if readErr == io.EOF {
			return total, nil
		}
		if readErr != nil {
			return total, readErr
		}
	}
	return total, nil
}

func isGeoBlocked(location string, body []byte) bool {
	if location != "" {
		for _, marker := range geoBlockMarkers {
			if containsASCIIFold(location, marker) {
				return true
			}
		}
	}
	if len(body) > 0 {
		for _, marker := range geoBlockMarkers {
			if containsASCIIFold(body, marker) {
				return true
			}
		}
	}
	return false
}

func containsASCIIFold[S ~string | ~[]byte](haystack S, lowerNeedle []byte) bool {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		return true
	}
	if len(haystack) < nLen {
		return false
	}
	firstLo := lowerNeedle[0]
	firstHi := firstLo
	if firstLo >= 'a' && firstLo <= 'z' {
		firstHi = firstLo - ('a' - 'A')
	}
	limit := len(haystack) - nLen
	for i := 0; i <= limit; i++ {
		if haystack[i] != firstLo && haystack[i] != firstHi {
			continue
		}
		if matchASCIIFold(haystack[i+1:i+nLen], lowerNeedle[1:]) {
			return true
		}
	}
	return false
}

func matchASCIIFold[S ~string | ~[]byte](a S, lowerNeedle []byte) bool {
	for i, want := range lowerNeedle {
		c := a[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != want {
			return false
		}
	}
	return true
}
