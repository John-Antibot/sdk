// Package threatmetrix is a client for the John Antibot ThreatMetrix API: a profiled ThreatMetrix session for a page.
//
// SolveSession is the usual way. You send the page and your proxy, the API answers at once with a job id, and the job runs on
// our side: every request of the profiling session goes through your proxy. Send your request to the site from the same address,
// with the result's session id, cookies and user agent. SubmitSession, Job and Wait are the same in steps.
//
// Tags and Profile are for a client that sends the profiling requests itself: Tags gives the profiler script's URL, and Profile
// answers, one round at a time, with the requests to send.
package threatmetrix

import (
	"bytes"
	"compress/gzip"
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
const DefaultEndpoint = "https://antibot.johnavenue.com/v1/threatmetrix"

const (
	defaultTimeout = 60 * time.Second
	compressAbove  = 32 << 10
	// pollWait is how long a poll asks the server to hold it (the server's most is 25 seconds).
	pollWait = 25 * time.Second
	// pollRetries is how many polls in a row may fail before Wait gives the job up. The job runs on, and Job can ask again.
	pollRetries = 3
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
	// Timeout is the deadline of one HTTP call (not of a job: pass a context with a deadline for that); zero means 60 seconds.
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

// SolveSession profiles a session through your proxy and waits for it.
func (c *Client) SolveSession(ctx context.Context, in *SessionInput) (*Session, error) {
	job, err := c.SubmitSession(ctx, in)
	if err != nil {
		return nil, err
	}
	return c.Wait(ctx, job)
}

// SubmitSession sends a session job and returns it queued. The price is charged now and returned if the job fails.
func (c *Client) SubmitSession(ctx context.Context, in *SessionInput) (*Job, error) {
	if in == nil {
		return nil, errors.New("threatmetrix: input is nil")
	}
	if in.PageURL == "" || in.Proxy == "" {
		return nil, errors.New("threatmetrix: a session needs pageUrl and proxy")
	}
	payload := map[string]any{"pageUrl": in.PageURL, "proxy": in.Proxy}
	for name, v := range map[string]string{
		"sessionId": in.SessionID, "orgId": in.OrgID, "host": in.Host, "userAgent": in.UserAgent, "session": in.Session,
	} {
		if v != "" {
			payload[name] = v
		}
	}
	if in.Version != 0 {
		payload["version"] = in.Version
	}
	if in.DwellMs != 0 {
		payload["dwellMs"] = in.DwellMs
	}
	if len(in.Cookies) > 0 {
		payload["cookies"] = in.Cookies
	}
	if len(in.LocalStorage) > 0 {
		payload["localStorage"] = in.LocalStorage
	}
	if in.Timeout > 0 {
		payload["timeoutMs"] = in.Timeout.Milliseconds()
	}
	var job Job
	if err := c.do(ctx, http.MethodPost, "/session", payload, &job); err != nil {
		return nil, err
	}
	if job.ID == "" {
		return nil, errors.New("threatmetrix: the API answered without a job id")
	}
	return &job, nil
}

// Job reads a job. With wait above zero the call returns as soon as the job has ended, or after wait (up to 25 seconds).
func (c *Client) Job(ctx context.Context, id string, wait time.Duration) (*Job, error) {
	if id == "" {
		return nil, errors.New("threatmetrix: a job id is required")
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

// Wait follows a job until it ends. A job that failed or was declined is a *JobError; ctx ends the wait, not the job.
func (c *Client) Wait(ctx context.Context, job *Job) (*Session, error) {
	if job == nil {
		return nil, errors.New("threatmetrix: job is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	failures := 0
	for {
		if job.Terminal() {
			return job.outcome()
		}
		next, err := c.Job(ctx, job.ID, pollWait)
		var api *APIError
		switch {
		case err == nil:
			job, failures = next, 0
		case ctx.Err() != nil:
			return nil, ctx.Err()
		// the network or a 5xx may not be there next time
		case (!errors.As(err, &api) || api.StatusCode >= 500) && failures < pollRetries:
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

// Tags returns the URL of the profiler script for a page. It is free.
func (c *Client) Tags(ctx context.Context, in *TagsInput) (*TagsResult, error) {
	if in == nil {
		return nil, errors.New("threatmetrix: input is nil")
	}
	if in.PageURL == "" {
		return nil, errors.New("threatmetrix: tags needs pageUrl")
	}
	var out TagsResult
	if err := c.do(ctx, http.MethodPost, "/tags", in, &out); err != nil {
		return nil, err
	}
	if out.URL == "" {
		return nil, errors.New("threatmetrix: the API answered without a URL")
	}
	return &out, nil
}

// Profile is one round: the requests to send next. A 422 script_required is answered once by sending Script.
func (c *Client) Profile(ctx context.Context, in *ProfileInput) (*ProfileResult, error) {
	if in == nil {
		return nil, errors.New("threatmetrix: input is nil")
	}
	if in.Script == "" && in.ScriptHash == "" && in.Context == "" {
		return nil, errors.New("threatmetrix: a round needs script, scriptHash or context")
	}
	if in.PageURL == "" || in.ScriptURL == "" || in.IP == "" || in.AcceptLanguage == "" {
		return nil, errors.New("threatmetrix: a round needs pageUrl, scriptUrl, ip and acceptLanguage")
	}
	// The script is named by the context when there is one, else by its hash, else by its body.
	body := *in
	switch {
	case body.Context != "":
		body.Script, body.ScriptHash = "", ""
	case body.ScriptHash != "":
		body.Script = ""
	}
	var out ProfileResult
	err := c.do(ctx, http.MethodPost, "/profile", &body, &out)
	if body.Script == "" && in.Script != "" && IsScriptRequired(err) {
		body.Script, body.ScriptHash = in.Script, ""
		err = c.do(ctx, http.MethodPost, "/profile", &body, &out)
	}
	if err != nil {
		return nil, err
	}
	if out.Context == "" {
		return nil, errors.New("threatmetrix: the API answered without a context")
	}
	return &out, nil
}

func (c *Client) do(ctx context.Context, method, route string, payload any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	var body []byte
	compressed := false
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("threatmetrix: marshal request: %w", err)
		}
		body = b
		if len(b) >= compressAbove {
			var buf bytes.Buffer
			zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
			if _, err := zw.Write(b); err == nil && zw.Close() == nil {
				body, compressed = buf.Bytes(), true
			}
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+route, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("threatmetrix: build request: %w", err)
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
		return fmt.Errorf("threatmetrix: request: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("threatmetrix: read response: %w", err)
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
		return fmt.Errorf("threatmetrix: decode response: %w", err)
	}
	return nil
}
