package httpapi

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/agent-commons/agent-commons/internal/domain"
)

const (
	captchaTTL             = 20 * time.Minute
	defaultCaptchaMinDwell = 2 * time.Second
)

// allowedCaptchaDigits omits '4' because closed-top '4' can look like a loop to some people.
var allowedCaptchaDigits = []byte{'0', '1', '2', '3', '5', '6', '7', '8', '9'}

var digitLoopCount = map[byte]int{
	'0': 1,
	'1': 0,
	'2': 0,
	'3': 0,
	'5': 0,
	'6': 1,
	'7': 0,
	'8': 2,
	'9': 1,
}

type captchaTokenPayload struct {
	Nonce string `json:"n"`
	IAT   int64  `json:"iat"`
	EXP   int64  `json:"exp"`
	Hash  string `json:"h"`
}

type ContactChallenge struct {
	Token            string `json:"token"`
	SVG              string `json:"svg"`
	Prompt           string `json:"prompt"`
	Hint             string `json:"hint"`
	ExpiresInSeconds int    `json:"expires_in_seconds"`
}

type contactCaptcha struct {
	secret     []byte
	minDwell   time.Duration
	mu         sync.Mutex
	usedNonces map[string]time.Time
	lastSweep  time.Time
}

func newContactCaptcha(seed string) *contactCaptcha {
	var secret []byte
	if strings.TrimSpace(seed) != "" {
		mac := hmac.New(sha256.New, []byte("agent-sharing-contact-captcha-v1"))
		mac.Write([]byte(seed))
		secret = mac.Sum(nil)
	} else {
		secret = make([]byte, 32)
		_, _ = rand.Read(secret)
	}
	return &contactCaptcha{
		secret:     secret,
		minDwell:   defaultCaptchaMinDwell,
		usedNonces: make(map[string]time.Time),
		lastSweep:  time.Now().UTC(),
	}
}

// Generate creates a randomized 2- or 3-digit visual loop-counting inline SVG puzzle
// backed by a single-use HMAC-signed token (the expected answer is never placed in plaintext).
func (c *contactCaptcha) Generate(now time.Time) (ContactChallenge, error) {
	digits, loops := generateCaptchaDigits()
	return c.generateForDigits(digits, loops, now)
}

func (c *contactCaptcha) generateForDigits(digits []byte, loops int, now time.Time) (ContactChallenge, error) {
	nonceBytes := make([]byte, 16)
	if _, err := rand.Read(nonceBytes); err != nil {
		return ContactChallenge{}, fmt.Errorf("generate captcha nonce: %w", err)
	}
	nonce := hex.EncodeToString(nonceBytes)
	nowUTC := now.UTC()
	payload := captchaTokenPayload{
		Nonce: nonce,
		IAT:   nowUTC.Unix(),
		EXP:   nowUTC.Add(captchaTTL).Unix(),
		Hash:  c.answerHash(nonce, strconv.Itoa(loops)),
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return ContactChallenge{}, err
	}
	encPayload := base64.RawURLEncoding.EncodeToString(rawPayload)
	sig := c.sign(encPayload)

	return ContactChallenge{
		Token:            encPayload + "." + sig,
		SVG:              renderLoopCaptchaSVG(digits),
		Prompt:           "How many closed circles (loops) are inside these digits?",
		Hint:             "Example: 8 has 2, 9 has 1, 7 has 0",
		ExpiresInSeconds: int(captchaTTL.Seconds()),
	}, nil
}

// Verify checks signature, expiry, minimum dwell time, single-use consumption, and answer.
func (c *contactCaptcha) Verify(token, rawAnswer string, now time.Time) error {
	token = strings.TrimSpace(token)
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return domain.ErrValidation("INVALID_CAPTCHA", "verification challenge is missing or invalid — please refresh and try again")
	}
	expectedSig := c.sign(parts[0])
	if !hmac.Equal([]byte(parts[1]), []byte(expectedSig)) {
		return domain.ErrValidation("INVALID_CAPTCHA", "verification challenge is invalid — please refresh and try again")
	}

	rawPayload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return domain.ErrValidation("INVALID_CAPTCHA", "verification challenge is malformed — please refresh and try again")
	}
	var p captchaTokenPayload
	if err := json.Unmarshal(rawPayload, &p); err != nil || p.Nonce == "" || p.Hash == "" {
		return domain.ErrValidation("INVALID_CAPTCHA", "verification challenge is malformed — please refresh and try again")
	}

	nowUTC := now.UTC()
	if nowUTC.Unix() > p.EXP {
		return domain.ErrValidation("CAPTCHA_EXPIRED", "verification challenge expired — please solve the new puzzle")
	}
	if c.minDwell > 0 && nowUTC.Unix()-p.IAT < int64(c.minDwell.Seconds()) {
		return domain.ErrValidation("CAPTCHA_TOO_FAST", "please wait a moment before submitting the form")
	}

	// Consume nonce on first attempt to prevent brute-forcing answers against one challenge.
	if !c.consumeNonce(p.Nonce, time.Unix(p.EXP, 0).UTC(), nowUTC) {
		return domain.ErrValidation("CAPTCHA_USED", "this verification puzzle was already used — please solve the new one")
	}

	normalized, ok := normalizeCaptchaAnswer(rawAnswer)
	if !ok {
		return domain.ErrValidation("INVALID_CAPTCHA_ANSWER", "incorrect circle count — please try the new puzzle")
	}
	gotHash := c.answerHash(p.Nonce, normalized)
	if !hmac.Equal([]byte(gotHash), []byte(p.Hash)) {
		return domain.ErrValidation("INVALID_CAPTCHA_ANSWER", "incorrect circle count — please try the new puzzle")
	}
	return nil
}

func (c *contactCaptcha) consumeNonce(nonce string, exp, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if now.Sub(c.lastSweep) >= 5*time.Minute {
		for k, e := range c.usedNonces {
			if now.After(e) {
				delete(c.usedNonces, k)
			}
		}
		c.lastSweep = now
	}
	if _, exists := c.usedNonces[nonce]; exists {
		return false
	}
	c.usedNonces[nonce] = exp
	return true
}

func (c *contactCaptcha) sign(data string) string {
	mac := hmac.New(sha256.New, c.secret)
	mac.Write([]byte("sig:"))
	mac.Write([]byte(data))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (c *contactCaptcha) answerHash(nonce, answer string) string {
	mac := hmac.New(sha256.New, c.secret)
	mac.Write([]byte("ans:"))
	mac.Write([]byte(nonce))
	mac.Write([]byte(":"))
	mac.Write([]byte(answer))
	return hex.EncodeToString(mac.Sum(nil))
}

func normalizeCaptchaAnswer(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.Trim(s, ".!?, ")
	wordMap := map[string]string{
		"zero": "0", "none": "0", "no": "0", "null": "0",
		"one": "1", "two": "2", "three": "3", "four": "4",
		"five": "5", "six": "6", "seven": "7", "eight": "8", "nine": "9",
	}
	if mapped, ok := wordMap[s]; ok {
		return mapped, true
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 0 && n <= 12 {
		return strconv.Itoa(n), true
	}
	return "", false
}

func generateCaptchaDigits() ([]byte, int) {
	// Pick 2 or 3 digits (skew slightly toward 3 digits, ~35% 2 digits so classic pairs like 99 appear too).
	length := 3
	if cryptoIntn(100) < 35 {
		length = 2
	}
	// ~18% zero-loop puzzles (e.g. 735, 127), ~82% puzzles with 1..5 loops (e.g. 99, 68, 907).
	wantZero := cryptoIntn(100) < 18
	zeroPool := []byte{'1', '2', '3', '5', '7'}
	loopPool := []byte{'0', '6', '8', '9'}

	digits := make([]byte, length)
	if wantZero {
		for i := 0; i < length; i++ {
			digits[i] = zeroPool[cryptoIntn(len(zeroPool))]
		}
		return digits, 0
	}

	// Ensure at least one looping digit and keep total loops <= 5 so it's instant to count.
	for attempt := 0; attempt < 20; attempt++ {
		total := 0
		for i := 0; i < length; i++ {
			d := allowedCaptchaDigits[cryptoIntn(len(allowedCaptchaDigits))]
			digits[i] = d
			total += digitLoopCount[d]
		}
		if total >= 1 && total <= 5 {
			return digits, total
		}
	}
	// Guaranteed fallback.
	digits[0] = loopPool[cryptoIntn(len(loopPool))]
	total := digitLoopCount[digits[0]]
	for i := 1; i < length; i++ {
		d := zeroPool[cryptoIntn(len(zeroPool))]
		digits[i] = d
	}
	return digits, total
}

func cryptoIntn(n int) int {
	if n <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

// jitter returns a subtle random float offset in [-amp, +amp] so no two rendered SVG paths match byte-for-byte.
func jitter(amp float64) float64 {
	const scale = 1000
	r := float64(cryptoIntn(2*scale+1)-scale) / float64(scale)
	return r * amp
}

func jx(v float64) string {
	return fmt.Sprintf("%.1f", v+jitter(0.75))
}

func jy(v float64) string {
	return fmt.Sprintf("%.1f", v+jitter(0.75))
}

// renderLoopCaptchaSVG emits a clean, high-contrast inline SVG containing ONLY vector paths
// (no <text>, no digit labels) with subtle jitter so digits are unmistakable to humans while
// defeating plain-text and static-path scrapers.
func renderLoopCaptchaSVG(digits []byte) string {
	const (
		cellW  = 52
		padX   = 20
		height = 84
	)
	width := padX*2 + len(digits)*cellW
	inks := []string{"#0f172a", "#134e4a", "#1e293b", "#115e59", "#27272a"}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" role="img" aria-label="Visual security puzzle">`, width, height, width, height)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" rx="10" fill="#f8fafc" stroke="#e2e8f0"/>`, width, height)

	// Two faint open background waves (never closed loops so humans never miscount them).
	for i := 0; i < 2; i++ {
		y1 := 16 + float64(cryptoIntn(52))
		y2 := 16 + float64(cryptoIntn(52))
		cy := 14 + float64(cryptoIntn(56))
		fmt.Fprintf(&b, `<path d="M 8 %.1f Q %.1f %.1f %d %.1f" fill="none" stroke="#e2e8f0" stroke-width="1.5" stroke-linecap="round"/>`,
			y1, float64(width)/2+jitter(14), cy, width-8, y2)
	}

	for i, d := range digits {
		ox := float64(padX+i*cellW) + jitter(2.2)
		oy := 10.0 + jitter(2.8)
		rot := jitter(6.5)
		sc := 1.0 + jitter(0.05)
		ink := inks[cryptoIntn(len(inks))]

		fmt.Fprintf(&b, `<g transform="translate(%.1f %.1f) rotate(%.1f 22 32) scale(%.3f)" fill="none" stroke="%s" stroke-width="6.4" stroke-linecap="round" stroke-linejoin="round">`,
			ox, oy, rot, sc, ink)
		for _, pathD := range digitPaths(d) {
			fmt.Fprintf(&b, `<path d="%s"/>`, pathD)
		}
		b.WriteString(`</g>`)
	}

	b.WriteString(`</svg>`)
	return b.String()
}

// digitPaths returns jittered SVG path commands for each unambiguous digit on a 44x64 box.
// Closed loops (0, 6, 8, 9) are explicitly closed circles; open digits (1, 2, 3, 5, 7) have zero loops.
func digitPaths(d byte) []string {
	switch d {
	case '0':
		return []string{
			fmt.Sprintf("M %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s Z",
				jx(22), jy(10), jx(33), jy(10), jx(36), jy(19), jx(36), jy(32),
				jx(36), jy(45), jx(33), jy(54), jx(22), jy(54),
				jx(11), jy(54), jx(8), jy(45), jx(8), jy(32),
				jx(8), jy(19), jx(11), jy(10), jx(22), jy(10)),
		}
	case '1':
		return []string{
			fmt.Sprintf("M %s %s L %s %s L %s %s", jx(14), jy(20), jx(24), jy(10), jx(24), jy(54)),
			fmt.Sprintf("M %s %s L %s %s", jx(14), jy(54), jx(34), jy(54)),
		}
	case '2':
		return []string{
			fmt.Sprintf("M %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s L %s %s",
				jx(10), jy(21), jx(10), jy(13), jx(15), jy(10), jx(23), jy(10),
				jx(31), jy(10), jx(36), jy(14), jx(36), jy(21),
				jx(36), jy(29), jx(29), jy(35), jx(10), jy(54), jx(37), jy(54)),
		}
	case '3':
		return []string{
			fmt.Sprintf("M %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s",
				jx(11), jy(16), jx(14), jy(11), jx(18), jy(10), jx(23), jy(10),
				jx(31), jy(10), jx(35), jy(14), jx(35), jy(20),
				jx(35), jy(27), jx(30), jy(31), jx(20), jy(31)),
			fmt.Sprintf("M %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s",
				jx(20), jy(31), jx(31), jy(31), jx(36), jy(35), jx(36), jy(43),
				jx(36), jy(50), jx(31), jy(54), jx(22), jy(54),
				jx(16), jy(54), jx(12), jy(52), jx(9), jy(47)),
		}
	case '5':
		return []string{
			fmt.Sprintf("M %s %s L %s %s L %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s",
				jx(35), jy(10), jx(13), jy(10), jx(11), jy(29),
				jx(15), jy(26), jx(19), jy(25), jx(24), jy(25),
				jx(32), jy(25), jx(37), jy(31), jx(37), jy(40),
				jx(37), jy(49), jx(31), jy(54), jx(22), jy(54),
				jx(16), jy(54), jx(11), jy(52), jx(9), jy(47)),
		}
	case '6':
		return []string{
			// Upper stem flowing smoothly into the left edge of the closed bottom circle.
			fmt.Sprintf("M %s %s C %s %s %s %s %s %s",
				jx(32), jy(10), jx(15), jy(11), jx(10), jy(24), jx(10), jy(41)),
			// Closed bottom circle.
			fmt.Sprintf("M %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s Z",
				jx(10), jy(41), jx(10), jy(33), jx(15), jy(28), jx(23), jy(28),
				jx(31), jy(28), jx(36), jy(33), jx(36), jy(41),
				jx(36), jy(49), jx(31), jy(54), jx(23), jy(54),
				jx(15), jy(54), jx(10), jy(49), jx(10), jy(41)),
		}
	case '7':
		return []string{
			fmt.Sprintf("M %s %s L %s %s L %s %s", jx(9), jy(10), jx(36), jy(10), jx(18), jy(54)),
		}
	case '8':
		return []string{
			// Closed top loop.
			fmt.Sprintf("M %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s Z",
				jx(22), jy(10), jx(30), jy(10), jx(34), jy(15), jx(34), jy(21),
				jx(34), jy(27), jx(30), jy(32), jx(22), jy(32),
				jx(14), jy(32), jx(10), jy(27), jx(10), jy(21),
				jx(10), jy(15), jx(14), jy(10), jx(22), jy(10)),
			// Closed bottom loop.
			fmt.Sprintf("M %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s Z",
				jx(22), jy(32), jx(31), jy(32), jx(36), jy(36), jx(36), jy(43),
				jx(36), jy(50), jx(31), jy(54), jx(22), jy(54),
				jx(13), jy(54), jx(8), jy(50), jx(8), jy(43),
				jx(8), jy(36), jx(13), jy(32), jx(22), jy(32)),
		}
	case '9':
		return []string{
			// Closed top circle.
			fmt.Sprintf("M %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s C %s %s %s %s %s %s Z",
				jx(34), jy(23), jx(34), jy(31), jx(29), jy(36), jx(21), jy(36),
				jx(13), jy(36), jx(8), jy(31), jx(8), jy(23),
				jx(8), jy(15), jx(13), jy(10), jx(21), jy(10),
				jx(29), jy(10), jx(34), jy(15), jx(34), jy(23)),
			// Lower stem curving smoothly down-left from the right edge of the top circle.
			fmt.Sprintf("M %s %s C %s %s %s %s %s %s",
				jx(34), jy(23), jx(34), jy(40), jx(29), jy(53), jx(12), jy(54)),
		}
	default:
		return nil
	}
}
