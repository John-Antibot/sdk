package perimeterx

import "time"

// SensorInput is a sensor job: the page and the requester's proxy. The API loads the page and its PerimeterX sensor script through
// the proxy, runs the served script in a sandbox, and answers with the cookies the solve earned (_px3, _pxvid, _pxde, ...).
type SensorInput struct {
	// PageURL is the page the sensor runs on. The site must be approved for your key.
	PageURL string
	// Proxy is the proxy the solve goes through, in any form a provider prints: http://user:pass@host:port, https://, socks5://,
	// socks5h://, host:port, host:port:user:pass or user:pass@host:port. It must have a public address: the cookies are for the
	// address it exits from.
	Proxy string
	// ScriptURL is the sensor script's URL (init.js or main.min.js), when you already know it. Left out, the API reads it off the
	// page.
	ScriptURL string
	// UserAgent is your client's user agent: the exact user agent of a Chrome 156, 157 or 158 on macOS, or left out to get one in
	// Result.UserAgent (send that one to the site).
	UserAgent string
	// AcceptLanguage is the Accept-Language the solve sends (default en-US,en;q=0.9).
	AcceptLanguage string
	// Session keeps the same device across jobs and calls.
	Session string
	// DwellMs is how long the script runs on the page, 1,000 to 90,000; zero is the API's choice.
	DwellMs int
	// Cookies seed the request's jar for PageURL's host (bare name/value pairs).
	Cookies map[string]string
	// LocalStorage and SessionStorage seed the page's storage (for example the storage of this device's last result).
	LocalStorage   map[string]string
	SessionStorage map[string]string
	// Timeout is the job's wall in the API's unit; zero is the API's default (120 seconds), the most is 300.
	Timeout time.Duration
}

// CaptchaInput is a captcha job: the page the block is on (or the block's own 412 JSON) and the requester's proxy. ScriptURL is
// the block's captcha script URL with its query (u= and v=); left out, the API reads the block off the page.
type CaptchaInput = SensorInput

// Result is what a finished PerimeterX job holds.
type Result struct {
	Task string `json:"task,omitempty"`
	// Cookies are the cookies a browser on the page would send now, by name: _px3, _pxvid, _pxde and the ones the solve left.
	Cookies map[string]string `json:"cookies,omitempty"`
	// UserAgent is the browser the cookies are for: send it in each request to the site, from the same proxy.
	UserAgent string `json:"userAgent"`
	// Session is the device the solve ran as: send it as Session in the next job for the same site session.
	Session string `json:"session,omitempty"`
	// Headers are the browser's client hints for UserAgent (sec-ch-ua, sec-ch-ua-mobile, sec-ch-ua-platform).
	Headers map[string]string `json:"headers,omitempty"`
	// Storage and SessionStorage are what the script wrote to localStorage and sessionStorage: send them in this device's next job.
	Storage        map[string]string `json:"storage,omitempty"`
	SessionStorage map[string]string `json:"sessionStorage,omitempty"`
	AppID          string            `json:"appId,omitempty"`
	ExitIP         string            `json:"exitIp,omitempty"`
	Requests       int               `json:"requests,omitempty"`
	Ms             int64             `json:"ms,omitempty"`
}

// Cookie returns the value of one cookie of the result ("" when it has none).
func (r *Result) Cookie(name string) string {
	if r == nil {
		return ""
	}
	return r.Cookies[name]
}

// PX3 is the _px3 cookie of the result ("" when it has none).
func (r *Result) PX3() string { return r.Cookie("_px3") }

// Job states.
const (
	StateQueued   = "queued"
	StateRunning  = "running"
	StateDone     = "done"
	StateFailed   = "failed"
	StateDeclined = "declined"
)

// Job is a solve as the API reports it.
type Job struct {
	ID     string  `json:"id"`
	State  string  `json:"state"`
	Task   string  `json:"task,omitempty"`
	Error  string  `json:"error,omitempty"`
	Retry  bool    `json:"retry,omitempty"`
	Result *Result `json:"result,omitempty"`
}

// Terminal says the job has ended.
func (j *Job) Terminal() bool {
	return j.State != StateQueued && j.State != StateRunning
}

func (j *Job) outcome() (*Result, error) {
	switch j.State {
	case StateDone:
		if j.Result == nil {
			return nil, &JobError{ID: j.ID, State: j.State, Message: "the job is done without a result"}
		}
		return j.Result, nil
	default:
		return nil, &JobError{ID: j.ID, State: j.State, Message: j.Error, Retry: j.Retry}
	}
}
