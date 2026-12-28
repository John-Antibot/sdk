package threatmetrix

import "time"

// SessionInput is one held profiling session: the API loads the page through your proxy and populates the session for you.
type SessionInput struct {
	// PageURL is the guarded page the session is for, for example the sign-in page. The site must be approved for your key.
	PageURL string
	// Proxy is the proxy the session goes through, in any form a provider prints: http://user:pass@host:port, socks5://,
	// host:port:user:pass. It must have a public address and keep it: a sticky session or a static proxy. Send your request to
	// the site from the same address.
	Proxy string
	// SessionID, with OrgID and Host, profiles a session you already hold: the page is not loaded. Leave all three empty and the
	// session is read off the page, and Result.SessionID says which it is.
	SessionID string
	OrgID     string // the 8 character organization id
	Host      string // the site's ThreatMetrix host, such as tmx.example.com
	// Version is the site's profiler generation, 3 or 5; zero is read off the page, else 5.
	Version int
	// UserAgent is the Chrome on macOS to run as; empty: the API picks one, and Result.UserAgent says which.
	UserAgent string
	// Session keeps the same collected device across jobs.
	Session string
	// DwellMs is how long the profiler runs on the page, 1,000 to 60,000; zero is 4,000.
	DwellMs int
	// Cookies are the page's cookies your client already holds, by name.
	Cookies map[string]string
	// LocalStorage is the Storage of this device's last result: a returning device.
	LocalStorage map[string]string
	// Timeout is the job's wall, from 10 seconds to the most the API allows (90 on the hosted API); zero is the API's default (60).
	Timeout time.Duration
}

// Session is what a finished job holds: the profiled session, and the browser it was made as. Use it from the same proxy.
type Session struct {
	SessionID string `json:"sessionId"`
	OrgID     string `json:"orgId"`
	Host      string `json:"host"`
	UserAgent string `json:"userAgent"`
	// FinalURL is where the page load landed, when the job loaded the page.
	FinalURL string `json:"finalUrl,omitempty"`
	// Cookies are the page's and the ThreatMetrix host's cookies, by host then name.
	Cookies map[string]map[string]string `json:"cookies"`
	// Storage is what the profiler wrote to localStorage: send it as LocalStorage in this device's next session.
	Storage       map[string]string `json:"storage,omitempty"`
	SessionParams string            `json:"sessionParams,omitempty"`
	Stats         Stats             `json:"stats"`
}

// Stats says what the job sent.
type Stats struct {
	Requests      int      `json:"requests"`
	Accepted      int      `json:"accepted"`      // answered with a 2xx
	WebRTCSkipped int      `json:"webrtcSkipped"` // STUN and TURN probes, which no HTTP proxy carries
	Collector     bool     `json:"collector"`     // the collector script was fetched and run
	Rounds        int      `json:"rounds"`
	Families      []string `json:"families,omitempty"`
}

// Job states.
const (
	StateQueued   = "queued"
	StateRunning  = "running"
	StateDone     = "done"
	StateFailed   = "failed"
	StateDeclined = "declined"
)

// Job is a session job as the API reports it.
type Job struct {
	ID            string   `json:"id"`
	State         string   `json:"state"`
	Task          string   `json:"task,omitempty"`
	Error         string   `json:"error,omitempty"`         // when failed or declined
	Retry         bool     `json:"retry,omitempty"`         // when declined: send a new job
	Result        *Session `json:"result,omitempty"`        // when done
	ResultExpired bool     `json:"resultExpired,omitempty"` // when done: the API no longer holds the result
}

// Terminal says the job has ended.
func (j *Job) Terminal() bool { return j.State != StateQueued && j.State != StateRunning }

func (j *Job) outcome() (*Session, error) {
	if j.State != StateDone {
		return nil, &JobError{ID: j.ID, State: j.State, Message: j.Error, Retry: j.Retry}
	}
	switch {
	case j.Result != nil:
		return j.Result, nil
	case j.ResultExpired:
		return nil, &JobError{ID: j.ID, State: j.State, Message: "the job is done but the API no longer holds its result"}
	default:
		return nil, &JobError{ID: j.ID, State: j.State, Message: "the job is done without a result"}
	}
}

// TagsInput asks for the URL of the profiler script. Name it by Host, OrgID and SessionID, or give the page's HTML, or a URL to
// read back.
type TagsInput struct {
	PageURL   string `json:"pageUrl"` // the page that profiles; the site must be approved for your key
	Host      string `json:"host,omitempty"`
	OrgID     string `json:"orgId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	Extra     string `json:"extra,omitempty"`   // the third argument some sites pass to profile()
	Version   int    `json:"version,omitempty"` // 3 or 5; zero is 5
	Iframe    bool   `json:"iframe,omitempty"`  // the .htm document form
	PageHTML  string `json:"pageHtml,omitempty"`
	URL       string `json:"url,omitempty"` // read this profiler URL instead of building one
	Session   string `json:"session,omitempty"`
}

// TagsResult is the profiler URL and what it carries.
type TagsResult struct {
	URL       string `json:"url"`
	Host      string `json:"host"`
	OrgID     string `json:"orgId"`
	SessionID string `json:"sessionId"`
	Version   int    `json:"version"`
	Session   string `json:"session"`
}

// ProfileInput is one round of a profiling session that your client walks itself. The first round sends Script (or ScriptHash);
// each later one sends the last result's Context and, in Answers, the bodies of the requests that round marked Await. Keep
// Script set on every round: it is sent only when the API asks for it.
type ProfileInput struct {
	Script     string `json:"script,omitempty"` // the profiler script, as the site served it
	ScriptHash string `json:"scriptHash,omitempty"`
	Context    string `json:"context,omitempty"`
	PageURL    string `json:"pageUrl"`
	PageHTML   string `json:"pageHtml,omitempty"`
	ScriptURL  string `json:"scriptUrl"` // the URL Script was fetched from
	OrgID      string `json:"orgId,omitempty"`
	SessionID  string `json:"sessionId,omitempty"` // both are read from ScriptURL when empty
	UserAgent  string `json:"userAgent,omitempty"`
	// IP is the address your client sends the requests from.
	IP             string   `json:"ip"`
	AcceptLanguage string   `json:"acceptLanguage"`
	Session        string   `json:"session,omitempty"`
	DwellMs        int      `json:"dwellMs,omitempty"`
	Answers        []Answer `json:"answers,omitempty"`
	// Cookies are those a script can read (not thx_guid or tmx_guid, which stay in your cookie jar).
	Cookies      map[string]string `json:"cookies,omitempty"`
	LocalStorage map[string]string `json:"localStorage,omitempty"` // the first round only; the context carries it after
}

// Answer is the response to a request marked Await.
type Answer struct {
	ID          string `json:"id,omitempty"`
	URL         string `json:"url"`
	Status      int    `json:"status,omitempty"`
	Body        string `json:"body"`
	ContentType string `json:"contentType,omitempty"`
}

// Request is one request for your client to send.
type Request struct {
	ID          string            `json:"id"`
	Role        string            `json:"role"`
	Kind        string            `json:"kind"` // script, iframe, img, xhr, fetch, beacon or webrtc
	Method      string            `json:"method"`
	URL         string            `json:"url"`
	Body        string            `json:"body,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	AtMs        int               `json:"atMs"`            // when to send it, from the session's start
	Await       bool              `json:"await,omitempty"` // send its response body in the next round
}

// ProfileResult is one round: send Requests in order, then, unless Done, call again.
type ProfileResult struct {
	Requests      []Request         `json:"requests"`
	Done          bool              `json:"done"`
	Suspended     bool              `json:"suspended,omitempty"`
	Context       string            `json:"context"`
	SessionParams string            `json:"sessionParams,omitempty"`
	Headers       map[string]string `json:"headers"` // the client hints of the device
	Session       string            `json:"session"`
	UserAgent     string            `json:"userAgent"`
	OrgID         string            `json:"orgId"`
	SessionID     string            `json:"sessionId"`
}
