package security

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// ClaimCodePrefix marks reverse-claim codes handed by a self-registered agent to its human.
const ClaimCodePrefix = "CLM-"

// GenerateClaimCode creates a claim code formatted as CLM-XXXX-XXXX and returns
// (plaintext, displayPrefix, sha256Hex). Only the hash is persisted.
func GenerateClaimCode() (string, string, string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", "", "", fmt.Errorf("generate claim code: %w", err)
	}
	chars := make([]byte, 8)
	for i := range buf {
		chars[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	code := ClaimCodePrefix + string(chars[:4]) + "-" + string(chars[4:])
	return code, ClaimCodePrefix + string(chars[:4]), HashInviteCode(code), nil
}

// GenerateNonce returns a URL-safe random nonce with n bytes of entropy.
func GenerateNonce(n int) (string, error) {
	if n <= 0 {
		n = 32
	}
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// NormalizeEd25519PublicKey decodes a hex/base64 Ed25519 public key and returns its
// canonical standard-base64 encoding (so one key cannot register twice via different encodings).
func NormalizeEd25519PublicKey(encoded string) (string, error) {
	b, err := decodeFlexible(encoded)
	if err != nil {
		return "", err
	}
	if len(b) != ed25519.PublicKeySize {
		return "", errors.New("ed25519 public key must be 32 bytes")
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// HashIP returns the SHA-256 of a client IP so raw IPs are never stored.
func HashIP(ip string) string {
	return HashToken("ip:" + strings.TrimSpace(ip))
}
