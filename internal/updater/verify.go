package updater

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

// ReleaseSigningPubKey is the optional base64-encoded 32-byte Ed25519 public key
// used to verify checksums.sha256.sig on official releases. It may be injected at
// build time via -ldflags; when non-empty, signature verification is strictly required.
var ReleaseSigningPubKey = ""

const maxDownloadBytes int64 = 256 << 20 // 256 MiB hard safety cap

var allowedGitHubDownloadHosts = map[string]bool{
	"github.com":                             true,
	"api.github.com":                         true,
	"objects.githubusercontent.com":          true,
	"release-assets.githubusercontent.com":   true,
	"github-releases.githubusercontent.com":  true,
	"uploads.github.com":                     true,
}

// ValidateDownloadURL checks that rawURL is safe to fetch update artifacts from.
// In default mode (allowCustomHost == false), only HTTPS URLs pointing to official
// GitHub release hosts are permitted.
func ValidateDownloadURL(rawURL string, allowCustomHost bool) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("empty download URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid download URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return errors.New("download URL missing host")
	}
	if allowCustomHost {
		if scheme != "https" && scheme != "http" {
			return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
		}
		return nil
	}
	if scheme != "https" {
		return fmt.Errorf("refusing non-HTTPS update URL %q", u.Scheme)
	}
	if !allowedGitHubDownloadHosts[host] {
		return fmt.Errorf("refusing update download from untrusted host %q", host)
	}
	return nil
}

// ParseChecksums parses a standard shasum/sha256sum file into a filename -> lowercase sha256 map.
func ParseChecksums(content string) map[string]string {
	out := make(map[string]string)
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(strings.TrimSpace(fields[0]))
		if len(digest) != 64 {
			continue
		}
		if _, err := hex.DecodeString(digest); err != nil {
			continue
		}
		name := strings.TrimPrefix(strings.TrimSpace(fields[1]), "*")
		name = strings.TrimPrefix(name, "./")
		if name == "" {
			continue
		}
		out[name] = digest
	}
	return out
}

// ChecksumsSigningPayload constructs the canonical signed message binding a release
// version to its checksums.sha256 content so signatures cannot be replayed across versions.
func ChecksumsSigningPayload(version, checksumsRaw string) []byte {
	ver := strings.TrimPrefix(strings.TrimSpace(version), "v")
	return []byte("openlapwing-release:" + ver + "\n" + checksumsRaw)
}

// VerifyChecksumsSignature verifies checksums.sha256 against an Ed25519 signature.
// When pubKeyBase64 is empty, verification is skipped (HTTPS + GitHub host allowlist + SHA-256).
// When pubKeyBase64 is non-empty, verification fails closed on any missing or invalid signature.
func VerifyChecksumsSignature(version, checksumsRaw, sigBase64, pubKeyBase64 string) error {
	pubKeyBase64 = strings.TrimSpace(pubKeyBase64)
	if pubKeyBase64 == "" {
		return nil
	}
	pubBytes, err := base64.StdEncoding.DecodeString(pubKeyBase64)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return errors.New("embedded update signing public key is invalid")
	}
	sigBase64 = strings.TrimSpace(sigBase64)
	if sigBase64 == "" {
		return fmt.Errorf("release %s is missing checksums.sha256.sig", version)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(sigBase64)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return fmt.Errorf("release %s has malformed signature", version)
	}
	payload := ChecksumsSigningPayload(version, checksumsRaw)
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), payload, sigBytes) {
		return fmt.Errorf("release %s signature verification failed", version)
	}
	return nil
}

// VerifyFileSHA256 computes the SHA-256 digest of path and compares it against expectedHex.
func VerifyFileSHA256(path, expectedHex string) error {
	want := strings.ToLower(strings.TrimSpace(expectedHex))
	if len(want) != 64 {
		return fmt.Errorf("invalid expected SHA-256 digest %q", expectedHex)
	}
	if _, err := hex.DecodeString(want); err != nil {
		return fmt.Errorf("invalid expected SHA-256 digest: %w", err)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open file for checksum: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("hash file: %w", err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return fmt.Errorf("SHA-256 mismatch: expected %s, got %s", want, got)
	}
	return nil
}
