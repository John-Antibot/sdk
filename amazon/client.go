// Package amazon is a client for the John Antibot Amazon API: the parts of an Amazon sign-in that need its compute, the answers to
// Amazon's two browser checks (RXC, and AWS WAF's challenge) and the metadata1 of a sign-in form.
//
// The caller makes every request to Amazon, through its own client and proxy, and reads its pages. The password, the 2FA key
// and the email are never sent to the API.
package amazon

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// DefaultEndpoint is the hosted API base used when Config.Endpoint is empty.
const DefaultEndpoint = "https://antibot.johnavenue.com/v1/amazon"

const defaultTimeout = 60 * time.Second
const compressAbove = 32 << 10

// HTTPDoer is the transport for API calls; *http.Client satisfies it.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Config configures the API connection.
type Config struct {
	Endpoint   string
	APIKey     string
	OrgKey     string
	Timeout    time.Duration
	HTTPClient HTTPDoer
}

// Client sends API calls and is safe for concurrent use.
type Client struct {
	endpoint string
	apiKey   string
	orgKey   string
	timeout  time.Duration
	http     HTTPDoer
	// held are the hashes of the scripts the API has taken from this client. A script changes a few times a day at most.
	held sync.Map
}

// New builds a Client.
func New(config Config) (*Client, error) {
	endpoint := strings.TrimRight(config.Endpoint, "/")
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	timeout := config.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	httpClient := config.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Transport: &http.Transport{}}
	}
	return &Client{endpoint: endpoint, apiKey: config.APIKey, orgKey: config.OrgKey, timeout: timeout, http: httpClient}, nil
}

// Endpoint returns the configured API base URL.
func (c *Client) Endpoint() string { return c.endpoint }

// ScriptHash is a script's SHA-256 as ScriptHash fields take it: the digest of its bytes in lowercase hex.
func ScriptHash(script string) string {
	sum := sha256.Sum256([]byte(script))
	return hex.EncodeToString(sum[:])
}

// Metadata returns the metadata1 of one post of a sign-in form.
func (c *Client) Metadata(ctx context.Context, in MetadataInput) (*MetadataResult, error) {
	if in.PageURL == "" || in.Script == "" && in.ScriptHash == "" {
		return nil, errors.New("amazon: metadata needs pageUrl and script or scriptHash")
	}
	if in.Scripts.URLs == nil {
		in.Scripts.URLs = []string{}
	}
	if in.Scripts.InlineHashes == nil {
		in.Scripts.InlineHashes = []int32{}
	}
	if in.Fields == nil {
		in.Fields = []Field{}
	}
	body := struct {
		*MetadataInput
		LoadedAt int64 `json:"loadedAt,omitempty"`
	}{MetadataInput: &in}
	if !in.LoadedAt.IsZero() {
		body.LoadedAt = in.LoadedAt.UnixMilli()
	}
	var out MetadataResult
	if err := c.send(ctx, "/metadata", body, &in.Script, &in.ScriptHash, &out); err != nil {
		return nil, err
	}
	if out.Metadata1 == "" {
		return nil, errors.New("amazon: the API answered without metadata1")
	}
	return &out, nil
}

// WAF returns the answer to an AWS WAF challenge.
func (c *Client) WAF(ctx context.Context, in WAFInput) (*WAFResult, error) {
	if in.PageURL == "" || in.Script == "" && in.ScriptHash == "" || in.Goku.Key == "" || in.Goku.IV == "" || in.Goku.Context == "" || len(in.Inputs) == 0 {
		return nil, errors.New("amazon: waf needs pageUrl, goku, inputs and script or scriptHash")
	}
	var out WAFResult
	if err := c.send(ctx, "/waf", &in, &in.Script, &in.ScriptHash, &out); err != nil {
		return nil, err
	}
	if out.Path == "" || len(out.Body) == 0 {
		return nil, errors.New("amazon: the API answered without a body")
	}
	return &out, nil
}

// requestIDLength is that of a page's ue_id, which goes at byte 6 of a cmc: after the time and "1|".
const requestIDLength = 20

// RXC answers Amazon's own browser check: the URL that passes it, or the value of a page's rxc cookie, and its cmc if asked.
func (c *Client) RXC(ctx context.Context, in RXCInput) (*RXCResult, error) {
	if in.PageURL == "" || in.Script == "" && in.ScriptHash == "" {
		return nil, errors.New("amazon: rxc needs pageUrl and script or scriptHash")
	}
	if in.CMC != nil && len(in.CMC.RequestID) != requestIDLength {
		return nil, errors.New("amazon: rxc needs the page's request id (ue_id), 20 characters, for its cmc")
	}
	var out RXCResult
	if err := c.send(ctx, "/rxc", &in, &in.Script, &in.ScriptHash, &out); err != nil {
		return nil, err
	}
	if out.URL == "" && out.Value == "" && !out.NoValue {
		return nil, errors.New("amazon: the API answered without a url or a value")
	}
	if in.CMC != nil {
		if out.CMC == "" {
			out.CMC = in.CMC.Previous
		} else {
			value, err := base64.StdEncoding.DecodeString(out.CMC)
			if err != nil || len(value) < 6+requestIDLength {
				return nil, errors.New("amazon: the API answered with a cmc that is none")
			}
			for i := range requestIDLength { // the API left these blank
				value[6+i] ^= in.CMC.RequestID[i]
			}
			out.CMC = base64.StdEncoding.EncodeToString(value)
		}
	}
	return &out, nil
}

// send posts body, in which script and hash lie, naming the script by the given hash, else by its own hash once the API has
// taken it, else by its text. A 422 script_required is answered once by sending the text.
func (c *Client) send(ctx context.Context, route string, body any, script, hash *string, out any) error {
	text, sum := *script, ""
	if text != "" {
		sum = ScriptHash(text)
		if _, ok := c.held.Load(sum); ok && *hash == "" {
			*hash = sum
		}
	}
	if *hash != "" {
		*script = ""
	}
	err := c.post(ctx, route, body, out)
	if *script == "" && text != "" && IsScriptRequired(err) {
		c.held.Delete(sum)
		*script, *hash = text, ""
		err = c.post(ctx, route, body, out)
	}
	if err == nil && *script != "" {
		c.held.Store(sum, true)
	}
	return err
}

func (c *Client) post(ctx context.Context, route string, payload any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("amazon: marshal request: %w", err)
	}
	compressed := false
	if len(body) >= compressAbove {
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if _, err := zw.Write(body); err == nil && zw.Close() == nil {
			body, compressed = buf.Bytes(), true
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+route, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("amazon: build request: %w", err)
	}
	req.Header.Set("content-type", "application/json")
	if compressed {
		req.Header.Set("content-encoding", "gzip")
	}
	if c.apiKey != "" {
		req.Header.Set("x-api-key", c.apiKey)
	}
	if c.orgKey != "" {
		req.Header.Set("x-org-key", c.orgKey)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("amazon: request: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("amazon: read response: %w", err)
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &failure)
		message := failure.Error
		if message == "" {
			message = strings.TrimSpace(string(data))
		}
		if message == "" {
			message = res.Status
		}
		return &APIError{StatusCode: res.StatusCode, Message: message}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("amazon: decode response: %w", err)
	}
	return nil
}
