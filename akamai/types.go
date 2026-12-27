package akamai

import "net/http"

// SensorInput is one sensor_data call. On the first call of a chain set Script (or ScriptHash); on later calls set Context.
type SensorInput struct {
	// Script is the Akamai script body, exactly as the page served it. Keep it set on later calls: it is sent only when the API
	// asks for it.
	Script string
	// ScriptHash, when set, is sent in place of Script on a chain's first call (see the ScriptHash function).
	ScriptHash string
	// Context is the last result's Context. Leave empty to start a chain.
	Context string
	// PageURL is the URL of the page that loaded the script.
	PageURL string
	// PageHTML is that page's HTML. Optional: the script then reads the page it thinks it is on.
	PageHTML string
	// ScriptURL is the absolute src of the script tag, query included.
	ScriptURL string
	// UserAgent is the browser fetching and posting as: Chrome 157 or 158 on macOS (156 is deprecated: still served). Optional:
	// left out, the service picks one and the result's UserAgent says which; use it for every request of the session.
	UserAgent string
	// IP is the address the payload will be posted from.
	IP string
	// Timezone is the IANA zone of IP's place, such as Europe/London. Optional: left out, the client looks it up (see
	// Config.NoExitZone), and the API places IP when the client cannot.
	Timezone string
	// AcceptLanguage is sent by that browser, for example en-US,en;q=0.9.
	AcceptLanguage string
	// Abck and Bmsz are the values of the _abck and bm_sz cookies, as your cookie jar holds them now.
	Abck, Bmsz string
	// Version is "2", "3" or "1.75". Optional.
	Version string
	// Session keeps one browser identity across calls. Leave empty for a new identity; send a result's Session to continue it.
	Session string
}

// SBSDInput is one SBSD call. The fields it shares with SensorInput mean the same.
type SBSDInput struct {
	Script     string
	ScriptHash string
	Context    string
	PageURL    string
	PageHTML   string
	// ScriptURL is the absolute src of the SBSD script tag, query included.
	ScriptURL      string
	UserAgent      string
	IP             string
	Timezone       string
	AcceptLanguage string
	// UUID is the v parameter of ScriptURL.
	UUID string
	// O is the value of the sbsd_o cookie, else of bm_so.
	O       string
	Session string
}

// TelemetryInput is one Akamai-BM-Telemetry call (version 3 scripts only). The fields it shares with SensorInput mean the same.
type TelemetryInput struct {
	Script         string
	ScriptHash     string
	Context        string
	PageURL        string
	PageHTML       string
	ScriptURL      string
	UserAgent      string
	IP             string
	Timezone       string
	AcceptLanguage string
	Abck, Bmsz     string
	// J is the j value of the site's get_params answer, exactly as received. Optional.
	J string
	// Version is "3". Optional.
	Version string
	Session string
}

// TelemetryParamsInput asks for the script's get_params path. The fields it shares with SensorInput mean the same.
type TelemetryParamsInput struct {
	Script         string
	ScriptHash     string
	Context        string
	PageURL        string
	PageHTML       string
	ScriptURL      string
	UserAgent      string
	AcceptLanguage string
	Session        string
}

// PixelInput is one pixel call. It stands alone: there is no chain.
type PixelInput struct {
	// Script is the pixel script body.
	Script string
	// HTMLVar is the value of bazadebezolkohpepadr on the page.
	HTMLVar string
	// ScriptVar is accepted and not needed: the script computes it itself.
	ScriptVar string
	// ScriptURL is the absolute URL of the pixel script.
	ScriptURL string
	// PageURL is the URL of the page that loaded it.
	PageURL        string
	UserAgent      string
	IP             string
	Timezone       string
	AcceptLanguage string
	Session        string
}

// PayloadResult is the answer of a chained call.
type PayloadResult struct {
	// Payload is the sensor_data value, the SBSD body, the telemetry header value or the get_params path.
	Payload string `json:"payload"`
	// Context carries the chain's state: send it in the next call of this chain.
	Context string `json:"context"`
	// Headers are the sec-ch-ua headers of the device. Send them with your requests to the site.
	Headers map[string]string `json:"headers"`
	// Session continues this browser identity in the next call, also in another chain.
	Session string `json:"session"`
	// UserAgent is the browser the payload was made as. Post with it.
	UserAgent string `json:"userAgent"`
}

// PixelResult is the answer of a pixel call.
type PixelResult struct {
	Payload string `json:"payload"`
	// PostURL is where the pixel script posts Payload.
	PostURL   string            `json:"postUrl"`
	Headers   map[string]string `json:"headers"`
	Session   string            `json:"session"`
	UserAgent string            `json:"userAgent"`
}

// HTTPHeaders returns Headers ready to merge into a request to the site.
func (r *PayloadResult) HTTPHeaders() http.Header {
	if r == nil {
		return http.Header{}
	}
	return httpHeaders(r.Headers)
}

// HTTPHeaders returns Headers ready to merge into a request to the site.
func (r *PixelResult) HTTPHeaders() http.Header {
	if r == nil {
		return http.Header{}
	}
	return httpHeaders(r.Headers)
}

func httpHeaders(headers map[string]string) http.Header {
	h := http.Header{}
	for name, value := range headers {
		if value != "" {
			h.Set(name, value)
		}
	}
	return h
}
