package updater

import (
	"cmp"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const sha256HexLen = 64

func resolveSHA256(apiDigest, body string) (string, error) {
	var apiHash string
	if s := strings.TrimSpace(apiDigest); s != "" {
		if len(s) <= 7 || !strings.EqualFold(s[:7], "sha256:") {
			return "", fmt.Errorf("unsupported asset digest format: %q", s)
		}
		var err error
		if apiHash, err = normalizeSHA256Hex(s[7:]); err != nil {
			return "", fmt.Errorf("invalid asset sha256 digest: %w", err)
		}
	}
	bodyHash, err := extractBodySHA256(body, ExpectedAssetName)
	if err != nil {
		return "", err
	}
	if apiHash != "" && bodyHash != "" && subtle.ConstantTimeCompare([]byte(apiHash), []byte(bodyHash)) != 1 {
		return "", errors.New("SHA-256 digest mismatch between API and release notes")
	}
	if out := cmp.Or(apiHash, bodyHash); out != "" {
		return out, nil
	}
	return "", fmt.Errorf("release missing SHA-256 digest: %w", ErrReleaseAssetPending)
}

func extractBodySHA256(body, assetName string) (string, error) {
	lines, assetLower := strings.Split(body, "\n"), strings.ToLower(assetName)
	var primary, fallback []string
	for i, line := range lines {
		lower := strings.ToLower(line)
		hasAsset := strings.Contains(lower, assetLower)
		isLabel := isChecksumLabelLine(lower)
		if !hasAsset && !isLabel {
			continue
		}
		tokens := findHex64Tokens(lower)
		if len(tokens) == 0 && isLabel {
			tokens = nextNonEmptyLineHex64(lines, i+1)
		}
		if hasAsset {
			primary = appendUnique(primary, tokens)
		} else {
			fallback = appendUnique(fallback, tokens)
		}
	}
	if len(primary) > 1 {
		return "", errors.New("conflicting SHA-256 digests for asset in release notes")
	}
	if len(primary) == 1 {
		return primary[0], nil
	}
	if len(fallback) > 1 {
		return "", errors.New("conflicting SHA-256 digests in release notes")
	}
	if len(fallback) == 1 {
		return fallback[0], nil
	}
	return "", nil
}

func isChecksumLabelLine(lower string) bool {
	return strings.Contains(lower, "sha-256") ||
		strings.Contains(lower, "sha256") ||
		strings.Contains(lower, "checksum")
}

func appendUnique(dst, tokens []string) []string {
	for _, tok := range tokens {
		if !slices.Contains(dst, tok) {
			dst = append(dst, tok)
		}
	}
	return dst
}

func nextNonEmptyLineHex64(lines []string, start int) []string {
	for j := start; j < len(lines); j++ {
		if t := strings.TrimSpace(lines[j]); t != "" {
			return findHex64Tokens(strings.ToLower(t))
		}
	}
	return nil
}

func findHex64Tokens(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		if !isHexByte(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && isHexByte(s[j]) {
			j++
		}
		if j-i == sha256HexLen {
			out = append(out, s[i:j])
		}
		i = j
	}
	return out
}

func isHexByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func normalizeSHA256Hex(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) != sha256HexLen {
		return "", fmt.Errorf("expected %d hex chars, got %d", sha256HexLen, len(s))
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", errors.New("contains non-hex character")
	}
	return s, nil
}
