package perimeterx

// RoundInput is one round of a session or a captcha that your client walks itself. The first round sends Script (or
// ScriptHash); each later one sends the last result's Context and, in Answers, the bodies of the requests that round marked
// Await. Keep Script set on every round: it is sent only when the API asks for it.
type RoundInput struct {
	// Script is the PerimeterX script, as the site served it: for Sensor the sensor script (init.js, or main.min.js from the
	// PerimeterX cloud), for Captcha the block's captcha script.
	Script string `json:"script,omitempty"`
	// ScriptHash is the SHA-256 of Script in lowercase hex, sent in place of it when the API already holds the script.
	ScriptHash string `json:"scriptHash,omitempty"`
	// Context is the last result's Context. Empty starts a chain.
	Context string `json:"context,omitempty"`
	// PageURL is the page the script runs on: for Captcha the blocked page. The site must be approved for your key.
	PageURL  string `json:"pageUrl"`
	PageHTML string `json:"pageHtml,omitempty"` // that page's HTML
	// ScriptURL is the URL Script was fetched from. For Captcha it is the block's own script URL, with its query.
	ScriptURL string `json:"scriptUrl"`
	// AppID, UUID and VID are read from ScriptURL when empty: the app id from its path, the block's uuid and vid from its
	// query. Captcha needs the uuid.
	AppID string `json:"appId,omitempty"`
	UUID  string `json:"uuid,omitempty"`
	VID   string `json:"vid,omitempty"`
	// UserAgent is the Chrome (156 to 158) on macOS to run as; empty: the API picks one, and RoundResult.UserAgent says which.
	// Send every request of the session with it.
	UserAgent string `json:"userAgent,omitempty"`
	// IP is the address your client sends the requests from.
	IP             string `json:"ip"`
	AcceptLanguage string `json:"acceptLanguage"`
	// Session keeps the same device across rounds and calls.
	Session string `json:"session,omitempty"`
	// DwellMs is how long the script runs on the page, 1,000 to 90,000; zero is the API's choice.
	DwellMs int      `json:"dwellMs,omitempty"`
	Answers []Answer `json:"answers,omitempty"`
	// Cookies are those a script can read, by name: the first round only, the context carries them after.
	Cookies map[string]string `json:"cookies,omitempty"`
	// ScriptHeaders are the response headers of the script fetch (lower-case names, set-cookie omitted): the first round
	// only, the context carries them after.
	ScriptHeaders map[string]string `json:"scriptHeaders,omitempty"`
	// LocalStorage is the Storage of this device's last result: the first round only, the context carries it after.
	LocalStorage map[string]string `json:"localStorage,omitempty"`
	// SessionStorage is the sessionStorage of this device: the first round only, the context carries it after.
	SessionStorage map[string]string `json:"sessionStorage,omitempty"`
}

// Answer is the response to a request marked Await, or the body of a script the page loads. Name the request by N, or a script by
// URL.
type Answer struct {
	// N is the request's N. Nil for the body of a script, which URL names.
	N *int `json:"n,omitempty"`
	// URL is the script's URL, when it is not a request of a round.
	URL    string `json:"url,omitempty"`
	Status int    `json:"status,omitempty"`
	// Body is the response body. An empty one with no Status says the fetch failed, and the round asks for the request again.
	Body        string `json:"body"`
	ContentType string `json:"contentType,omitempty"`
	// Headers are the response headers (lower-case names, set-cookie omitted) when the client has them.
	Headers map[string]string `json:"headers,omitempty"`
}

// Request is one request for your client to send.
type Request struct {
	ID string `json:"id"`
	// N is the request's number: Answer.N when you answer it.
	N      int    `json:"n"`
	Role   string `json:"role"`
	Kind   string `json:"kind"` // script, iframe, img, xhr, fetch, beacon or webrtc
	Method string `json:"method"`
	URL    string `json:"url"`
	// Body is sent as is, with ContentType.
	Body        string            `json:"body,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	AtMs        int               `json:"atMs"`            // when to send it, from the round's start
	Await       bool              `json:"await,omitempty"` // send its response body in the next round
}

// RoundResult is one round: send Requests in order, then, unless Done, call again.
type RoundResult struct {
	Requests  []Request `json:"requests"`
	Done      bool      `json:"done"`
	Suspended bool      `json:"suspended,omitempty"`
	// Context is the chain's state: send it in the next round.
	Context string `json:"context"`
	// Cookies are what the page's script set that it can read (such as _px3), by name. Put them in your jar.
	Cookies map[string]string `json:"cookies,omitempty"`
	// Storage is what the script wrote to localStorage: send it as LocalStorage in this device's next chain.
	Storage map[string]string `json:"storage,omitempty"`
	// SessionStorage is what the script wrote to sessionStorage: send it as SessionStorage in this device's next chain.
	SessionStorage map[string]string `json:"sessionStorage,omitempty"`
	Headers        map[string]string `json:"headers"` // the client hints of the device
	Session        string            `json:"session"`
	UserAgent      string            `json:"userAgent"`
	AppID          string            `json:"appId"`
}
