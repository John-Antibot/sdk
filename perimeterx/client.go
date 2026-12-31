// Package perimeterx is a client for the John Antibot PerimeterX (HUMAN) API: earn a session's PerimeterX cookies (sensor) or
// answer a block's press-and-hold captcha through your own proxy.
//
// A solve is a job. You send the page and the proxy, the API answers at once with a job id, and the job runs on our side: the
// worker loads the page and the site's PerimeterX script through your proxy, runs the served script in a live sandbox, performs
// every request of the chain through the proxy, and answers with the cookies and the user agent the solve earned. SolveSensor
// and SolveCaptcha send a job and wait for it; SubmitSensor, SubmitCaptcha, Job and Wait are the same in steps. Spend the cookies
// from the same proxy exit, with Result.UserAgent.
package perimeterx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultEndpoint is the hosted API base used when Config.Endpoint is empty.
const DefaultEndpoint = "https://antibot.johnavenue.com/v1/perimeterx"

const (
	defaultTimeout = 40 * time.Second
	pollWait       = 25 * time.Second
	pollRetries    = 3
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
	// Timeout is the deadline of one HTTP call; zero means 40 seconds.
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

// SolveSensor earns a session's PerimeterX cookies through in.Proxy and waits for the result.
func (c *Client) SolveSensor(ctx context.Context, in *SensorInput) (*Result, error) {
	job, err := c.SubmitSensor(ctx, in)
	if err != nil {
		return nil, err
	}
	return c.Wait(ctx, job)
}

// SolveCaptcha answers a block's captcha through in.Proxy and waits for the result.
func (c *Client) SolveCaptcha(ctx context.Context, in *CaptchaInput) (*Result, error) {
	job, err := c.SubmitCaptcha(ctx, in)
	if err != nil {
		return nil, err
	}
	return c.Wait(ctx, job)
}

// SubmitSensor sends a sensor job and returns it queued: its ID is what Job and Wait take. The price is charged now and returned
// if the job fails or is declined.
func (c *Client) SubmitSensor(ctx context.Context, in *SensorInput) (*Job, error) {
	return c.submit(ctx, "/sensor", "a sensor solve", in)
}

// SubmitCaptcha sends a captcha job and returns it queued.
func (c *Client) SubmitCaptcha(ctx context.Context, in *CaptchaInput) (*Job, error) {
	return c.submit(ctx, "/captcha", "a captcha solve", in)
}

func (c *Client) submit(ctx context.Context, route, what string, in *SensorInput) (*Job, error) {
	if in == nil {
		return nil, errors.New("perimeterx: " + what + " input is nil")
	}
	if in.PageURL == "" || in.Proxy == "" {
		return nil, errors.New("perimeterx: " + what + " needs pageUrl and a proxy")
	}
	body := map[string]any{
		"pageUrl": in.PageURL, "proxy": in.Proxy, "scriptUrl": in.ScriptURL, "userAgent": in.UserAgent,
		"acceptLanguage": in.AcceptLanguage, "session": in.Session, "dwellMs": in.DwellMs,
		"timeoutMs": in.Timeout.Milliseconds(),
	}
	if len(in.Cookies) > 0 {
		body["cookies"] = in.Cookies
	}
	if len(in.LocalStorage) > 0 {
		body["localStorage"] = in.LocalStorage
	}
	if len(in.SessionStorage) > 0 {
		body["sessionStorage"] = in.SessionStorage
	}
	for k, v := range body {
		switch x := v.(type) {
		case string:
			if x == "" {
				delete(body, k)
			}
		case int:
			if x == 0 {
				delete(body, k)
			}
		case int64:
			if x == 0 {
				delete(body, k)
			}
		}
	}
	var job Job
	if err := c.do(ctx, http.MethodPost, route, body, &job); err != nil {
		return nil, err
	}
	if job.ID == "" {
		return nil, errors.New("perimeterx: the API answered without a job id")
	}
	return &job, nil
}

// Job reads a job. With wait above zero the call returns as soon as the job has ended, or after wait (up to 25 seconds) with the
// state it has.
func (c *Client) Job(ctx context.Context, id string, wait time.Duration) (*Job, error) {
	if id == "" {
		return nil, errors.New("perimeterx: a job id is required")
	}
	path := "/jobs/" + url.PathEscape(id)
	if wait > 0 {
		path += "?wait=" + strconv.Itoa(int((wait+time.Second-1)/time.Second))
	}
	var job Job
	if err := c.do(ctx, http.MethodGet, path, nil, &job); err != nil {
		return nil, err
	}
	return &job, nil
}

// Wait follows a job until it ends and returns its Result. A job that failed or was declined is a *JobError (IsDeclined); ctx
// ends the wait, not the job.
func (c *Client) Wait(ctx context.Context, job *Job) (*Result, error) {
	if job == nil {
		return nil, errors.New("perimeterx: job is nil")
	}
	failures := 0
	for {
		if job.Terminal() {
			return job.outcome()
		}
		next, err := c.Job(ctx, job.ID, pollWait)
		switch {
		case err == nil:
			job, failures = next, 0
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case retryable(err) && failures < pollRetries:
			failures++
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		default:
			return nil, err
		}
	}
}

func (c *Client) do(ctx context.Context, method, route string, payload any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("perimeterx: marshal request: %w", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+route, body)
	if err != nil {
		return fmt.Errorf("perimeterx: build request: %w", err)
	}
	req.Header.Set("content-type", "application/json")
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
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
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

func retryable(err error) bool {
	var api *APIError
	if errors.As(err, &api) {
		return api.StatusCode >= 500
	}
	return true
}
