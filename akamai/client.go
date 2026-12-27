// Package akamai is a client for the John Antibot Akamai Bot Manager API, and computes Akamai's SEC-CPT challenge itself.
//
// Generation is stateless. The caller fetches the page and its Akamai script through its own client and proxy, sends the script
// here, and posts the returned payload to the site itself from the IP it named.
//
// Sensor, SBSD, telemetry and telemetry-params calls form chains. The first call of a page load sends the script (Script, or
// ScriptHash once the API has seen that body); each later call sends the last result's Context. A new page load, and every SBSD
// block page, starts a new chain. When the API no longer holds a script it answers 422 script_required: the client then sends the
// same call once more with Script, so keep it set on every call.
package akamai

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/John-Antibot/sdk/datadome"
)

// DefaultEndpoint is the hosted API base used when Config.Endpoint is empty.
const DefaultEndpoint = "https://antibot.johnavenue.com/v1/akamai"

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
	// NoExitZone turns the zone lookup off: by default a call without a Timezone asks free geolocation services, directly,
	// which zone its IP is in (once per address).
	NoExitZone bool
}

// Client sends API calls and is safe for concurrent use.
type Client struct {
	endpoint string
	apiKey   string
	orgKey   string
	timeout  time.Duration
	http     HTTPDoer
	exitZone func(context.Context, string) string // nil: nothing is looked up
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
	c := &Client{endpoint: endpoint, apiKey: config.APIKey, orgKey: config.OrgKey, timeout: timeout, http: httpClient}
	if !config.NoExitZone {
		c.exitZone = datadome.ExitZone
	}
	return c, nil
}

// Endpoint returns the configured API base URL.
func (c *Client) Endpoint() string { return c.endpoint }

// zone is what a call reports as its timezone: the caller's, else that of the address the payload is posted from. "" leaves
// the API to place the address.
func (c *Client) zone(ctx context.Context, timezone, ip string) string {
	if timezone != "" || c.exitZone == nil {
		return timezone
	}
	return c.exitZone(ctx, ip)
}

// ScriptHash is a script's SHA-256 as ScriptHash fields take it: the digest of its bytes in lowercase hex.
func ScriptHash(script string) string {
	sum := sha256.Sum256([]byte(script))
	return hex.EncodeToString(sum[:])
}

// GenerateSensor returns the next sensor_data for the _abck cookie. Post {"sensor_data": Payload} to ScriptURL as
// text/plain;charset=UTF-8.
func (c *Client) GenerateSensor(ctx context.Context, in *SensorInput) (*PayloadResult, error) {
	if in == nil {
		return nil, errors.New("akamai: input is nil")
	}
	if in.IP == "" || in.AcceptLanguage == "" || in.Abck == "" || in.Bmsz == "" {
		return nil, errors.New("akamai: a sensor needs ip, acceptLanguage, abck and bmsz")
	}
	return c.chained(ctx, "/sensor", chain{in.Script, in.ScriptHash, in.Context, in.PageURL, in.PageHTML, in.ScriptURL, in.UserAgent, in.Session}, map[string]string{
		"ip": in.IP, "acceptLanguage": in.AcceptLanguage, "abck": in.Abck, "bmsz": in.Bmsz, "version": in.Version, "timezone": in.Timezone,
	})
}

// GenerateSBSD returns the next SBSD body. Post {"body": Payload} as application/json to ScriptURL without its query (keep
// ?t=… when the script URL has a t parameter).
func (c *Client) GenerateSBSD(ctx context.Context, in *SBSDInput) (*PayloadResult, error) {
	if in == nil {
		return nil, errors.New("akamai: input is nil")
	}
	if in.IP == "" || in.AcceptLanguage == "" || in.UUID == "" || in.O == "" {
		return nil, errors.New("akamai: sbsd needs ip, acceptLanguage, uuid and o")
	}
	return c.chained(ctx, "/sbsd", chain{in.Script, in.ScriptHash, in.Context, in.PageURL, in.PageHTML, in.ScriptURL, in.UserAgent, in.Session}, map[string]string{
		"ip": in.IP, "acceptLanguage": in.AcceptLanguage, "uuid": in.UUID, "o": in.O, "timezone": in.Timezone,
	})
}

// GenerateTelemetry returns a whole Akamai-BM-Telemetry header value. Make one for every protected request.
func (c *Client) GenerateTelemetry(ctx context.Context, in *TelemetryInput) (*PayloadResult, error) {
	if in == nil {
		return nil, errors.New("akamai: input is nil")
	}
	if in.IP == "" || in.AcceptLanguage == "" || in.Abck == "" || in.Bmsz == "" {
		return nil, errors.New("akamai: telemetry needs ip, acceptLanguage, abck and bmsz")
	}
	return c.chained(ctx, "/telemetry", chain{in.Script, in.ScriptHash, in.Context, in.PageURL, in.PageHTML, in.ScriptURL, in.UserAgent, in.Session}, map[string]string{
		"ip": in.IP, "acceptLanguage": in.AcceptLanguage, "abck": in.Abck, "bmsz": in.Bmsz, "j": in.J, "version": in.Version, "timezone": in.Timezone,
	})
}

// TelemetryParams returns, as Payload, the path and query of the script's get_params request. GET it on the site and pass the j of
// the answer, with this result's Context, to GenerateTelemetry. It is free.
func (c *Client) TelemetryParams(ctx context.Context, in *TelemetryParamsInput) (*PayloadResult, error) {
	if in == nil {
		return nil, errors.New("akamai: input is nil")
	}
	return c.chained(ctx, "/telemetry-params", chain{in.Script, in.ScriptHash, in.Context, in.PageURL, in.PageHTML, in.ScriptURL, in.UserAgent, in.Session}, map[string]string{
		"acceptLanguage": in.AcceptLanguage,
	})
}

// GeneratePixel returns the form body of the pixel script's post. Post Payload to PostURL as application/x-www-form-urlencoded.
func (c *Client) GeneratePixel(ctx context.Context, in *PixelInput) (*PixelResult, error) {
	if in == nil {
		return nil, errors.New("akamai: input is nil")
	}
	if in.Script == "" || in.HTMLVar == "" || in.ScriptURL == "" || in.PageURL == "" || in.IP == "" || in.AcceptLanguage == "" {
		return nil, errors.New("akamai: a pixel needs script, htmlVar, scriptUrl, pageUrl, ip and acceptLanguage")
	}
	body := nonEmpty(map[string]string{
		"script": in.Script, "htmlVar": in.HTMLVar, "scriptVar": in.ScriptVar, "scriptUrl": in.ScriptURL, "pageUrl": in.PageURL,
		"userAgent": in.UserAgent, "ip": in.IP, "acceptLanguage": in.AcceptLanguage, "session": in.Session,
		"timezone": c.zone(ctx, in.Timezone, in.IP),
	})
	var out PixelResult
	if err := c.post(ctx, "/pixel", body, &out); err != nil {
		return nil, err
	}
	if out.Payload == "" || out.PostURL == "" {
		return nil, errors.New("akamai: the API answered without a payload")
	}
	return &out, nil
}

// chain is what the chained calls share.
type chain struct {
	script, scriptHash, context, pageURL, pageHTML, scriptURL, userAgent, session string
}

// chained sends one call of a chain, naming the script by the context when there is one, else by scriptHash, else by its body.
// A 422 script_required is answered once by sending the body: in place of scriptHash, or beside the context.
func (c *Client) chained(ctx context.Context, route string, ch chain, fields map[string]string) (*PayloadResult, error) {
	if ch.script == "" && ch.scriptHash == "" && ch.context == "" {
		return nil, errors.New("akamai: a call needs script, scriptHash or context")
	}
	if ch.pageURL == "" || ch.scriptURL == "" {
		return nil, errors.New("akamai: a call needs pageUrl and scriptUrl")
	}
	fields["pageUrl"], fields["pageHtml"], fields["scriptUrl"] = ch.pageURL, ch.pageHTML, ch.scriptURL
	fields["userAgent"], fields["session"] = ch.userAgent, ch.session
	if ip := fields["ip"]; ip != "" { // telemetry-params posts nothing and has none
		fields["timezone"] = c.zone(ctx, fields["timezone"], ip)
	}
	switch {
	case ch.context != "":
		fields["context"] = ch.context
	case ch.scriptHash != "":
		fields["scriptHash"] = ch.scriptHash
	default:
		fields["script"] = ch.script
	}
	body := nonEmpty(fields)
	var out PayloadResult
	err := c.post(ctx, route, body, &out)
	if _, sent := body["script"]; !sent && ch.script != "" && IsScriptRequired(err) {
		delete(body, "scriptHash")
		body["script"] = ch.script
		err = c.post(ctx, route, body, &out)
	}
	if err != nil {
		return nil, err
	}
	if out.Payload == "" {
		return nil, errors.New("akamai: the API answered without a payload")
	}
	return &out, nil
}

// nonEmpty leaves out the empty optionals.
func nonEmpty(fields map[string]string) map[string]string {
	for k, v := range fields {
		if v == "" {
			delete(fields, k)
		}
	}
	return fields
}

func (c *Client) post(ctx context.Context, route string, payload any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("akamai: marshal request: %w", err)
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
		return fmt.Errorf("akamai: build request: %w", err)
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
		return fmt.Errorf("akamai: request: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("akamai: read response: %w", err)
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
		return fmt.Errorf("akamai: decode response: %w", err)
	}
	return nil
}
