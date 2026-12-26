package amazon

import (
	"encoding/json"
	"time"
)

// MetadataInput describes one post of a sign-in form, for its metadata1 field.
type MetadataInput struct {
	// Session keeps one machine: the same Session has the same screen, GPU, canvas, lsUbid and time zone. Leave it empty for a new
	// one and send the result's Session from then on. Up to 256 characters.
	Session string `json:"session,omitempty"`
	// UserAgent is the browser you fetch and post as.
	UserAgent string `json:"userAgent,omitempty"`
	// Timezone is the zone of the exit, for example America/Los_Angeles. Or set IP, the exit's address, and it is looked up.
	Timezone string `json:"timezone,omitempty"`
	IP       string `json:"ip,omitempty"`
	// PageURL is the URL of the page with the form, Referrer the page before it.
	PageURL  string `json:"pageUrl"`
	Referrer string `json:"referrer,omitempty"`
	// Script is the page's FWCIMAssets script. Keep it set: it is sent once, and then only its hash until the API asks for it
	// again.
	Script string `json:"script,omitempty"`
	// ScriptHash, when set, is sent in place of Script (see the ScriptHash function).
	ScriptHash string `json:"scriptHash,omitempty"`
	// Scripts is what the page loads.
	Scripts Scripts `json:"scripts"`
	// Fields are the form's inputs, in page order.
	Fields []Field `json:"fields"`
	// LoadedAt is when you loaded the page. Optional.
	LoadedAt time.Time `json:"-"`
}

// Scripts is what a page loads: the script URLs and the hash of each inline script.
type Scripts struct {
	URLs         []string `json:"urls"`
	InlineHashes []int32  `json:"inlineHashes"`
}

// Field is one input of the form. It carries no value: the number of characters typed, and for the email their checksum.
type Field struct {
	// ID is the input's id on the page.
	ID string `json:"id"`
	// Type is the input's type attribute, when it is not text, password or email: tel.
	Type string `json:"type,omitempty"`
	// Length is the number of characters typed, 0 for an input you did not touch.
	Length int `json:"length"`
	// Checksum is the CRC32 of the email, in 8 hex digits. Send one for no other input.
	Checksum string `json:"checksum,omitempty"`
}

// MetadataResult is the answer of a Metadata call.
type MetadataResult struct {
	// Metadata1 is the value of the form's metadata1 field.
	Metadata1 string `json:"metadata1"`
	// WaitMs is how long after loading the page the payload says the form was sent. Wait that long before you post.
	WaitMs int `json:"waitMs"`
	// Session is the machine the payload was made as. Send it in the next call.
	Session string `json:"session"`
	// Headers are the client hints of that machine. Send them with your requests to Amazon.
	Headers map[string]string `json:"headers"`
}

// Goku is window.gokuProps of a challenge page (status 202).
type Goku struct {
	Key     string `json:"key"`
	IV      string `json:"iv"`
	Context string `json:"context"`
}

// WAFInput describes one answer to an AWS WAF challenge. The fields it shares with MetadataInput mean the same.
type WAFInput struct {
	Session   string `json:"session,omitempty"`
	UserAgent string `json:"userAgent,omitempty"`
	Timezone  string `json:"timezone,omitempty"`
	IP        string `json:"ip,omitempty"`
	// PageURL is the page that was answered with the challenge.
	PageURL string `json:"pageUrl"`
	// Goku is the page's window.gokuProps.
	Goku Goku `json:"goku"`
	// Script is the page's challenge.js.
	Script     string `json:"script,omitempty"`
	ScriptHash string `json:"scriptHash,omitempty"`
	// Inputs is the reply of the challenge's /inputs, as it came.
	Inputs json.RawMessage `json:"inputs"`
	// ExistingToken is the aws-waf-token cookie you hold, when you hold one.
	ExistingToken string `json:"existingToken,omitempty"`
}

// WAFResult is the answer of a WAF call: what to post to <directory of challenge.js>/<Path>?region=<inputs.challenge.region>.
// The reply of that post is {"token": …}, the aws-waf-token cookie; when it has "inputs" instead, call WAF with them.
type WAFResult struct {
	Path        string `json:"path"`
	ContentType string `json:"contentType"`
	Body        []byte `json:"body"`
	// WaitMs is how long the challenge should seem to have taken. Wait that long before you post.
	WaitMs  int               `json:"waitMs"`
	Session string            `json:"session"`
	Headers map[string]string `json:"headers"`
}

// RXCInput describes one run of Amazon's own browser check (window.rx). A new browser is sent through a page of its own
// (/nojavascript) before the sign-in form, and some pages run the check themselves and keep its answer in the cookie rxc.
type RXCInput struct {
	// Session is the machine, as in MetadataInput.
	Session string `json:"session,omitempty"`
	// UserAgent is the browser you fetch and post as.
	UserAgent string `json:"userAgent,omitempty"`
	// Timezone is the zone of the exit, or set IP, its address. For a page that runs the check itself.
	Timezone string `json:"timezone,omitempty"`
	IP       string `json:"ip,omitempty"`
	// PageURL is the whole URL of the page.
	PageURL string `json:"pageUrl"`
	// Key, for a page that runs the check itself: rx.h(userAgent + window.rx.sid) as 8 hex digits, computed by you, so that the
	// session id stays with you. Empty for /nojavascript.
	Key string `json:"key,omitempty"`
	// Script is every rx.ex64("…","load") call of the page, as written, in page order, joined by "\n", and nothing else of the
	// page. Keep it set: it is sent once, and then only its hash until the API asks for it again.
	Script string `json:"script,omitempty"`
	// ScriptHash, when set, is sent in place of Script (see the ScriptHash function).
	ScriptHash string `json:"scriptHash,omitempty"`
	// CMC, when set, asks for the page's cookie cmc too: for a page that loads LatencyInteractiveAsset.
	CMC *CMC `json:"cmc,omitempty"`
}

// CMC describes a page whose cookie cmc you want: what Amazon's latency script keeps of the visitor's mouse, clicks and
// scrolling on it. Set the result's CMC with Domain=.amazon.com; Path=/; Max-Age=300; Secure; SameSite=Lax.
type CMC struct {
	// Key is rx.h("<NONE>" + window.ue.sid) as 8 hex digits, computed by you.
	Key string
	// RequestID is the page's ue_id, 20 characters. It is not sent: the client puts it into the cookie.
	RequestID string
	// PageType is the page's ue_pty, "" when it has none.
	PageType string
	// OpenMs is how long after loading the page you will send your next request. 0: a few seconds, see the result's WaitMs.
	OpenMs int
	// Previous is the cmc you hold, "" without one. It is not sent; the result keeps it when the page would not rewrite it.
	Previous string
}

// MarshalJSON leaves out what stays with you: the request id and the cookie you hold.
func (c CMC) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Key      string `json:"key"`
		PageType string `json:"pageType,omitempty"`
		OpenMs   int    `json:"openMs,omitempty"`
		Had      bool   `json:"had,omitempty"`
	}{c.Key, c.PageType, c.OpenMs, c.Previous != ""})
}

// RXCResult is the answer of an RXC call: URL for /nojavascript, Value for a page that runs the check itself.
type RXCResult struct {
	// URL is where to go from /nojavascript, with that page as Referer.
	URL string `json:"url"`
	// Value is the page's cookie rxc (path=/; max-age=86400, on the page's host).
	Value string `json:"value"`
	// NoValue says the page sets no cookie rxc (Amazon's order list).
	NoValue bool `json:"noValue"`
	// CMC is the cookie cmc to hold when you leave the page, when you asked: a new one, or the Previous you gave.
	CMC string `json:"cmc"`
	// WaitMs is how long after you loaded the page to go to URL, to set Value or to send your next request.
	WaitMs  int    `json:"waitMs"`
	Session string `json:"session"`
}
