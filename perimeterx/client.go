// Package perimeterx is a client for the John Antibot PerimeterX (HUMAN) API: the requests of PerimeterX's collector and captcha
// scripts, for a client that sends them itself.
//
// Your client does every network request: through its own proxy, from its own address, with its own cookie jar. The API runs
// the scripts the site served and answers, one round at a time, with the requests to send next. Both tasks work the same way:
//
//   - Sensor is the regular session: the site's PerimeterX script (init.js, or main.min.js from the PerimeterX cloud) and the
//     collector requests that earn the session's cookies.
//   - Captcha is the block flow: the captcha script of a block page, and the requests of the press and hold.
//
// Send each round's Requests in order, put the response bodies of those marked Await in the next call's Answers together with
// the last Context, and call again until Done. Keep Script set on every round: it is sent only when the API asks for it.
// Session keeps one device across the rounds and across calls; Chrome 156 to 158 on macOS are served.
package perimeterx

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultEndpoint is the hosted API base used when Config.Endpoint is empty.
const DefaultEndpoint = "https://antibot.johnavenue.com/v1/perimeterx"

const (
	defaultTimeout = 60 * time.Second
	compressAbove  = 32 << 10
)

// HTTPDoer is the transport for API calls; *http.Client satisfies it.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Config configures the API connection.
type Config struct {
	Endpoint string
	APIKey   string
	OrgKey   string
	// Timeout is the deadline of one HTTP call; zero means 60 seconds.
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

// Sensor is one round of the regular session: the requests to send next. A 422 script_required is answered once by sending
// Script. ScriptURL is the URL the script was fetched from.
func (c *Client) Sensor(ctx context.Context, in *RoundInput) (*RoundResult, error) {
	return c.round(ctx, "/sensor", in)
}

// Captcha is one round of a block's captcha: the requests to send next. A 422 script_required is answered once by sending
// Script. ScriptURL is the block's own script URL, with its query, and PageURL the blocked page.
func (c *Client) Captcha(ctx context.Context, in *RoundInput) (*RoundResult, error) {
	return c.round(ctx, "/captcha", in)
}

func (c *Client) round(ctx context.Context, route string, in *RoundInput) (*RoundResult, error) {
	if in == nil {
		return nil, errors.New("perimeterx: a round needs an input")
	}
	if in.Script == "" && in.ScriptHash == "" && in.Context == "" {
		return nil, errors.New("perimeterx: a round needs script, scriptHash or context")
	}
	if in.PageURL == "" || in.ScriptURL == "" || in.IP == "" || in.AcceptLanguage == "" {
		return nil, errors.New("perimeterx: a round needs pageUrl, scriptUrl, ip and acceptLanguage")
	}
	// The script is named by the context when there is one, else by its hash, else by its body.
	body := *in // (a copy: the caller's input is not touched)
	switch {
	case body.Context != "":
		body.Script, body.ScriptHash = "", ""
	case body.ScriptHash != "":
		body.Script = ""
	}
	var out RoundResult
	err := c.do(ctx, route, &body, &out)
	if body.Script == "" && in.Script != "" && IsScriptRequired(err) {
		body.Script, body.ScriptHash = in.Script, ""
		err = c.do(ctx, route, &body, &out)
	}
	if err != nil {
		return nil, err
	}
	if out.Context == "" {
		return nil, errors.New("perimeterx: the API answered without a context")
	}
	return &out, nil
}

func (c *Client) do(ctx context.Context, route string, payload any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("perimeterx: marshal request: %w", err)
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
		return fmt.Errorf("perimeterx: build request: %w", err)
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
		return fmt.Errorf("perimeterx: request: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("perimeterx: read response: %w", err)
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
		return fmt.Errorf("perimeterx: decode response: %w", err)
	}
	return nil
}
