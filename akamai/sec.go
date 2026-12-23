package akamai

// SEC-CPT is Akamai's HTTP 428 challenge. Its proof of work is computed here: no API call, no API key, no charge.
//
//	ch, err := akamai.ParseSecChallenge(body) // the 428 body, JSON or HTML
//	step, err := ch.Solve(ctx, secCpt)        // the sec_cpt cookie of that reply
//	// wait step.WaitSeconds, then POST step.Payload to step.PostPath as text/plain;charset=UTF-8
//	next, ok := ch.NextRound(reply) // the POST's reply: a new token is another round, solved and posted without waiting
//	// when step.Sensors, post sensors for the script of step.BrandingPath (a new chain); then GET step.VerifyPath,
//	// whose reply can carry another round too.
//
// You are through when sec_cpt contains ~3~.
//
// The work: for answer i, SHA-256(sec + timestamp + nonce + (difficulty+i) + answer), read as a big-endian number, is divisible
// by difficulty+i, where sec is the sec_cpt cookie up to its first "~".

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
)

// SecChallenge is a parsed 428 body, or the next round a reply carries.
type SecChallenge struct {
	// Provider is "crypto", "behavioral" or "adaptive"; "" for a later round parsed on its own.
	Provider   string
	Token      string
	Timestamp  int64
	Nonce      string
	Difficulty int
	// Count is how many answers are asked for; 0 when the challenge does not say (ten are made).
	Count   int
	Timeout int
	// DurationSec is how long the site makes a browser wait before it posts (chlg_duration).
	DurationSec int
	// BrandingURL is the challenge page: branding_cust_url, else branding_url_content, else the iframe's src.
	BrandingURL string
	// VerifyURL is the verify_url of a behavioral challenge.
	VerifyURL string
}

// SecCptStep is what to do about one round of a challenge.
type SecCptStep struct {
	Provider string
	// Payload is the body to post as text/plain;charset=UTF-8; "" for behavioral, which posts none.
	Payload string
	// PostPath is where Payload posts, on the site; "" when there is none.
	PostPath string
	// VerifyPath is what to GET afterwards.
	VerifyPath string
	// BrandingPath is the challenge page, when the challenge names one.
	BrandingPath string
	// WaitSeconds is how long to wait before posting.
	WaitSeconds int
	// Sensors reports that a sensor chain is needed before verifying (behavioral and adaptive).
	Sensors bool
}

type secJSON struct {
	Challenge  string `json:"sec-cp-challenge"`
	Provider   string `json:"provider"`
	Token      string `json:"token"`
	Timestamp  int64  `json:"timestamp"`
	Nonce      string `json:"nonce"`
	Difficulty int    `json:"difficulty"`
	Count      int    `json:"count"`
	Timeout    int    `json:"timeout"`
	Duration   int    `json:"chlg_duration"`
	Branding   string `json:"branding_cust_url"`
	Branding2  string `json:"branding_url_content"`
	VerifyURL  string `json:"verify_url"`
}

// The HTML form: <iframe id="sec-cpt-if" provider="crypto" challenge="<base64 JSON>" data-duration=5 src="…">. Attributes may be
// unquoted, and the provider is on the tag, not in the JSON.
var (
	iframeTagRe  = regexp.MustCompile(`(?i)<iframe\b[^>]*\bchallenge\s*=[^>]*>`)
	iframeAttrRe = regexp.MustCompile(`([^\s"'<>/=]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'<>]+))`)
)

var errNotSecCpt = errors.New("akamai: body is not a sec-cpt challenge")

// ParseSecChallenge parses a 428 body in either form, or a reply that carries the next round (a token, no provider).
func ParseSecChallenge(body []byte) (*SecChallenge, error) {
	raw, attrs := body, map[string]string{}
	if tag := iframeTagRe.Find(body); tag != nil {
		for _, m := range iframeAttrRe.FindAllSubmatch(tag, -1) {
			attrs[strings.ToLower(string(m[1]))] = string(bytes.Join(m[2:], nil))
		}
		dec, err := base64.StdEncoding.DecodeString(attrs["challenge"])
		if err != nil {
			return nil, errors.New("akamai: sec-cpt iframe challenge is not base64 JSON")
		}
		raw = dec
	}
	var j secJSON
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, errNotSecCpt
	}
	c := &SecChallenge{
		Provider: j.Provider, Token: j.Token, Timestamp: j.Timestamp, Nonce: j.Nonce,
		Difficulty: j.Difficulty, Count: j.Count, Timeout: j.Timeout, DurationSec: j.Duration,
		BrandingURL: j.Branding, VerifyURL: j.VerifyURL,
	}
	if c.Provider == "" {
		c.Provider = attrs["provider"]
	}
	if c.DurationSec == 0 {
		c.DurationSec, _ = strconv.Atoi(attrs["data-duration"])
	}
	if c.BrandingURL == "" {
		c.BrandingURL = j.Branding2
	}
	if c.BrandingURL == "" {
		c.BrandingURL = attrs["src"]
	}
	if j.Challenge != "true" && c.Provider == "" && (c.Token == "" || c.Nonce == "" || c.Difficulty <= 0) {
		return nil, errNotSecCpt
	}
	return c, nil
}

// Solve does the proof of work for this session's sec_cpt cookie and says what to do with it. It takes a fraction of a second at
// the difficulties seen; ctx ends it early. A behavioral challenge has no work, and needs no cookie.
func (c *SecChallenge) Solve(ctx context.Context, secCpt string) (*SecCptStep, error) {
	switch c.Provider {
	case "crypto", "behavioral", "adaptive":
	case "":
		return nil, errors.New("akamai: this sec-cpt round names no provider: set Provider to the first challenge's (NextRound does)")
	default:
		return nil, fmt.Errorf("akamai: unknown sec-cpt provider %q", c.Provider)
	}
	step := &SecCptStep{
		Provider: c.Provider, VerifyPath: c.verifyPath(), BrandingPath: c.BrandingURL,
		WaitSeconds: c.DurationSec, Sensors: c.Provider != "crypto",
	}
	if c.Provider != "behavioral" {
		answers, err := c.answers(ctx, secCpt)
		if err != nil {
			return nil, err
		}
		step.Payload = powPayload(c.Token, answers)
		step.PostPath = "/_sec/verify?provider=" + c.Provider
	}
	return step, nil
}

// NextRound reads the reply to a posted proof of work, or to the verify request. A reply with a new token is another round: it
// keeps this challenge's provider and is solved and posted without waiting. ok is false when the reply carries none.
func (c *SecChallenge) NextRound(reply []byte) (next *SecChallenge, ok bool) {
	next, err := ParseSecChallenge(reply)
	if err != nil || next.Token == "" || next.Token == c.Token {
		return nil, false
	}
	if next.Provider == "" {
		next.Provider = c.Provider
	}
	if next.BrandingURL == "" {
		next.BrandingURL = c.BrandingURL
	}
	if next.VerifyURL == "" {
		next.VerifyURL = c.VerifyURL
	}
	return next, true
}

// verifyPath is the final GET: the challenge's own for behavioral, else static.
func (c *SecChallenge) verifyPath() string {
	if c.Provider == "behavioral" && c.VerifyURL != "" {
		if strings.HasPrefix(c.VerifyURL, "/") {
			return c.VerifyURL
		}
		return "/" + c.VerifyURL
	}
	return "/_sec/cp_challenge/verify"
}

const (
	// scriptAnswers is what Akamai's own challenge script sends.
	scriptAnswers = 10
	// The work is the server's choice of input, so it is bounded. Expected hashes are about answers × difficulty: 150,000 for
	// the observed difficulty of 15,000.
	maxPowAnswers = 32
	maxPowWork    = 3_000_000
)

// answerCount is how many answers to make, refusing a challenge that asks for more work than a real one does.
func answerCount(difficulty, count int) (int, error) {
	if count <= 0 {
		count = scriptAnswers
	}
	if difficulty <= 0 {
		return 0, errors.New("akamai: challenge has no difficulty")
	}
	if count > maxPowAnswers || difficulty > maxPowWork/count {
		return 0, fmt.Errorf("akamai: sec-cpt difficulty %d × %d answers is over the limit", difficulty, count)
	}
	return count, nil
}

// powHit reports whether msg's SHA-256, read big-endian, is divisible by d.
func powHit(msg []byte, d int) bool {
	rem := 0
	for _, b := range sha256.Sum256(msg) {
		rem = (rem<<8 | int(b)) % d
	}
	return rem == 0
}

func (c *SecChallenge) answers(ctx context.Context, secCpt string) ([]string, error) {
	sec, _, found := strings.Cut(secCpt, "~")
	if !found || sec == "" {
		return nil, errors.New("akamai: secCpt must be the sec_cpt cookie value (with its ~ fields)")
	}
	if c.Token == "" || c.Nonce == "" || c.Timestamp <= 0 {
		return nil, errors.New("akamai: challenge has no token, timestamp and nonce")
	}
	count, err := answerCount(c.Difficulty, c.Count)
	if err != nil {
		return nil, err
	}
	prefix := sec + strconv.FormatInt(c.Timestamp, 10) + c.Nonce
	answers := make([]string, count)
	for i := range answers {
		d := c.Difficulty + i
		msg := []byte(prefix + strconv.Itoa(d))
		n := len(msg)
		for tries := 0; ; tries++ {
			if tries%1024 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			msg = appendMathRandom(msg[:n])
			if powHit(msg, d) {
				answers[i] = string(msg[n:])
				break
			}
		}
	}
	return answers, nil
}

// appendMathRandom appends a V8 Math.random().toString(16): 53 random bits after the point, trailing zeros dropped.
func appendMathRandom(dst []byte) []byte {
	v := max(rand.Uint64()>>11, 1) << 3
	dst = append(dst, '0', '.')
	for shift := 52; shift >= 0; shift -= 4 {
		dst = append(dst, "0123456789abcdef"[v>>shift&0xf])
	}
	return bytes.TrimRight(dst, "0")
}

// powPayload is the body to post, spaced as the challenge script writes it.
func powPayload(token string, answers []string) string {
	quoted, _ := json.Marshal(token)
	list, _ := json.Marshal(answers)
	return `{"token": ` + string(quoted) + `, "answers": ` + string(list) + `}`
}
