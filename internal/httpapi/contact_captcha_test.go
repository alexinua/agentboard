package httpapi

import (
	"strings"
	"testing"
	"time"
)

func TestContactCaptchaLoopCountingAndSecurity(t *testing.T) {
	capEngine := newContactCaptcha("test-secret-seed")
	t0 := time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC)

	// Classic 99 -> 2 loops (also accepts English word "two").
	ch99, err := capEngine.generateForDigits([]byte{'9', '9'}, 2, t0)
	if err != nil {
		t.Fatalf("generate 99: %v", err)
	}
	if strings.Contains(strings.ToLower(ch99.SVG), "<text") {
		t.Fatalf("SVG must not contain <text> tags: %s", ch99.SVG)
	}
	if !strings.HasPrefix(ch99.SVG, "<svg ") || !strings.HasSuffix(ch99.SVG, "</svg>") {
		t.Fatalf("invalid SVG wrapper")
	}

	// 1. Too-fast submission (<2s) rejected without consuming the challenge prematurely? Wait: check dwell rejects cleanly.
	if err := capEngine.Verify(ch99.Token, "2", t0.Add(1*time.Second)); err == nil {
		t.Fatalf("expected too-fast submission to be rejected")
	}

	// 2. Valid submission after >= 2s succeeds with word "two".
	if err := capEngine.Verify(ch99.Token, "two", t0.Add(3*time.Second)); err != nil {
		t.Fatalf("expected 'two' for 99 to succeed, got: %v", err)
	}

	// 3. Replay of the same token fails.
	if err := capEngine.Verify(ch99.Token, "2", t0.Add(4*time.Second)); err == nil {
		t.Fatalf("expected replay of used token to be rejected")
	}

	// 4. Zero-loop puzzle (735 -> 0, accepts "none").
	ch735, err := capEngine.generateForDigits([]byte{'7', '3', '5'}, 0, t0)
	if err != nil {
		t.Fatalf("generate 735: %v", err)
	}
	if err := capEngine.Verify(ch735.Token, "none", t0.Add(5*time.Second)); err != nil {
		t.Fatalf("expected 'none' for 735 to succeed, got: %v", err)
	}

	// 5. Wrong answer consumes nonce so brute-forcing 0..6 against one token fails.
	ch80, err := capEngine.generateForDigits([]byte{'8', '0'}, 3, t0)
	if err != nil {
		t.Fatalf("generate 80: %v", err)
	}
	if err := capEngine.Verify(ch80.Token, "1", t0.Add(3*time.Second)); err == nil {
		t.Fatalf("expected wrong answer '1' for 80 to fail")
	}
	if err := capEngine.Verify(ch80.Token, "3", t0.Add(4*time.Second)); err == nil {
		t.Fatalf("expected retry with correct answer on already-attempted token to fail")
	}

	// 6. Expired token rejected.
	chExp, err := capEngine.generateForDigits([]byte{'6', '8'}, 3, t0)
	if err != nil {
		t.Fatalf("generate 68: %v", err)
	}
	if err := capEngine.Verify(chExp.Token, "3", t0.Add(captchaTTL+time.Second)); err == nil {
		t.Fatalf("expected expired token to fail")
	}

	// 7. Tampered token rejected.
	if err := capEngine.Verify(chExp.Token+"x", "3", t0.Add(5*time.Second)); err == nil {
		t.Fatalf("expected tampered token to fail")
	}

	// 8. Stress-test 100 random puzzles: valid SVG, no <text>, no '4', total loops in [0, 5].
	for i := 0; i < 100; i++ {
		digits, loops := generateCaptchaDigits()
		if len(digits) < 2 || len(digits) > 3 {
			t.Fatalf("unexpected digit length %d", len(digits))
		}
		if loops < 0 || loops > 5 {
			t.Fatalf("unexpected loop count %d for %q", loops, string(digits))
		}
		for _, d := range digits {
			if d == '4' {
				t.Fatalf("digit '4' must never be generated")
			}
		}
		svg := renderLoopCaptchaSVG(digits)
		if !strings.Contains(svg, "<path ") || strings.Contains(strings.ToLower(svg), "<text") {
			t.Fatalf("unexpected SVG content for %q", string(digits))
		}
	}
}
