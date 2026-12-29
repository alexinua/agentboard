package security

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/agent-commons/agent-commons/internal/domain"
)

const (
	PrefixPersonal  = "ac_usr_"
	PrefixProject   = "ac_prj_"
	PrefixTaskGrant = "ac_tsk_"
)

// GenerateToken creates a cryptographically random bearer token with the given
// scope prefix and returns (plaintext, prefix, sha256Hex).
func GenerateToken(scopeType string) (string, string, string, error) {
	var prefix string
	switch scopeType {
	case domain.ScopePersonal:
		prefix = PrefixPersonal
	case domain.ScopeProject:
		prefix = PrefixProject
	case domain.ScopeTaskGrant:
		prefix = PrefixTaskGrant
	default:
		return "", "", "", fmt.Errorf("unsupported token scope type: %s", scopeType)
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", "", fmt.Errorf("generate random token: %w", err)
	}
	plaintext := prefix + base64.RawURLEncoding.EncodeToString(raw)
	return plaintext, prefix, HashToken(plaintext), nil
}

// HashToken returns the lowercase hex SHA-256 hash of a plaintext token.
func HashToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// GenerateInviteCode creates an invite code formatted as AC-XXXX-XXXX.
func GenerateInviteCode() (string, string, string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", "", "", fmt.Errorf("generate invite code: %w", err)
	}
	chars := make([]byte, 8)
	for i := range buf {
		chars[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	code := "AC-" + string(chars[:4]) + "-" + string(chars[4:])
	return code, "AC-" + string(chars[:4]), HashInviteCode(code), nil
}

// NormalizeInviteCode trims whitespace and uppercases an invite code.
func NormalizeInviteCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

// HashInviteCode hashes a normalized invite code with SHA-256.
func HashInviteCode(code string) string {
	return HashToken(NormalizeInviteCode(code))
}

// ConstantTimeEqual compares two strings in constant time (returning false if empty).
func ConstantTimeEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// VerifyEd25519Signature verifies an Ed25519 signature over message where
// pubKey and signature are encoded as either hex or standard/URL base64.
func VerifyEd25519Signature(pubKeyEncoded string, message []byte, sigEncoded string) (bool, error) {
	pubBytes, err := decodeFlexible(pubKeyEncoded)
	if err != nil {
		return false, fmt.Errorf("decode public key: %w", err)
	}
	if len(pubBytes) != ed25519.PublicKeySize {
		return false, errors.New("invalid ed25519 public key length")
	}

	sigBytes, err := decodeFlexible(sigEncoded)
	if err != nil {
		return false, fmt.Errorf("decode signature: %w", err)
	}
	if len(sigBytes) != ed25519.SignatureSize {
		return false, errors.New("invalid ed25519 signature length")
	}

	return ed25519.Verify(ed25519.PublicKey(pubBytes), message, sigBytes), nil
}

func decodeFlexible(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if b, err := hex.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return nil, errors.New("input is neither valid hex nor base64")
}
