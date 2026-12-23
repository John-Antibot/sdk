package akamai

// Page parsing. Pure string work: no script runs here.
//
//   - sensor: <script src="/<seg>/…/<seg>"> (no v=<uuid>, no .js), the script whose posts carry {"sensor_data":…}.
//   - sbsd:   <script src="/<seg>/…?v=<uuid>[&t=<token>]">; a t parameter is a hard challenge (block page or a 429).
//   - pixel:  bazadebezolkohpepadr="<n>" plus <script src="…/akam/<n>/<id>">; the payload posts to …/akam/<n>/pixel_<id>.

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	scriptTagRe = regexp.MustCompile(`(?i)<script\b([^>]*)>`)
	srcAttrRe   = regexp.MustCompile(`(?i)\bsrc\s*=\s*["']([^"']+)["']`)
	uuidRe      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	pixelVarRe  = regexp.MustCompile(`bazadebezolkohpepadr\s*=\s*"?(\d+)"?`)
	pixelPathRe = regexp.MustCompile(`/akam/\d+/([A-Za-z0-9_-]+)$`)

	pixelVarIndexRe = regexp.MustCompile(`\bg=_\[(\d+)\]`)
	pixelStringRe   = regexp.MustCompile(`^\s*("(?:[^"\\]|\\.)*")\s*,?`)
)

type scriptTag struct {
	deferred bool
	url      *url.URL // resolved against the page
}

func scriptTags(html, pageURL string) []scriptTag {
	page, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	var out []scriptTag
	for _, m := range scriptTagRe.FindAllStringSubmatch(html, -1) {
		src := srcAttrRe.FindStringSubmatch(m[1])
		if src == nil {
			continue
		}
		u, err := page.Parse(strings.ReplaceAll(src[1], "&amp;", "&"))
		if err != nil {
			continue
		}
		out = append(out, scriptTag{deferred: strings.Contains(strings.ToLower(m[1]), "defer"), url: u})
	}
	return out
}

// SensorScript is a page's sensor script reference.
type SensorScript struct {
	Path string // path (and query, normally none)
	URL  string // absolute
}

// ParseSensorScript finds the sensor script: a script src with no uuid query, no .js suffix and at least four path segments,
// pixel excluded. Tags without defer win, and among equals the last. A page can carry a second look-alike script: when the body
// you fetch is not Akamai's, try the other.
func ParseSensorScript(html, pageURL string) (SensorScript, bool) {
	var best *url.URL
	bestDeferred := true
	for _, t := range scriptTags(html, pageURL) {
		if pixelPathRe.MatchString(t.url.Path) || uuidRe.MatchString(t.url.Query().Get("v")) ||
			strings.HasSuffix(strings.ToLower(t.url.Path), ".js") {
			continue
		}
		if len(strings.FieldsFunc(t.url.Path, func(r rune) bool { return r == '/' })) < 4 {
			continue
		}
		if best == nil || !t.deferred || bestDeferred {
			best, bestDeferred = t.url, t.deferred
		}
	}
	if best == nil {
		return SensorScript{}, false
	}
	path := best.EscapedPath()
	if best.RawQuery != "" {
		path += "?" + best.RawQuery
	}
	return SensorScript{Path: path, URL: best.String()}, true
}

// SBSDScript is a page's SBSD script reference.
type SBSDScript struct {
	Path string // path without query: payloads post here (plus ?t= on a hard block)
	URL  string // absolute src, query included
	UUID string // the v parameter
	T    string // the t parameter: non-empty on a hard challenge
}

// ParseSBSDScript finds the SBSD script: its src carries ?v=<uuid>.
func ParseSBSDScript(html, pageURL string) (SBSDScript, bool) {
	for _, t := range scriptTags(html, pageURL) {
		query := t.url.Query()
		if v := query.Get("v"); uuidRe.MatchString(v) {
			return SBSDScript{Path: t.url.EscapedPath(), URL: t.url.String(), UUID: v, T: query.Get("t")}, true
		}
	}
	return SBSDScript{}, false
}

// PixelRefs are a page's pixel check references.
type PixelRefs struct {
	HTMLVar   string // the bazadebezolkohpepadr value
	ScriptURL string // absolute …/akam/<n>/<id>
	PostURL   string // absolute …/akam/<n>/pixel_<id>
}

// ParsePixel extracts the pixel's HTML var and its script and post URLs.
func ParsePixel(html, pageURL string) (PixelRefs, bool) {
	v := pixelVarRe.FindStringSubmatch(html)
	if v == nil {
		return PixelRefs{}, false
	}
	for _, t := range scriptTags(html, pageURL) {
		m := pixelPathRe.FindStringSubmatch(t.url.Path)
		if m == nil {
			continue
		}
		post := *t.url
		post.Path, post.RawPath = strings.TrimSuffix(post.Path, m[1])+"pixel_"+m[1], ""
		return PixelRefs{HTMLVar: v[1], ScriptURL: t.url.String(), PostURL: post.String()}, true
	}
	return PixelRefs{}, false
}

// ParsePixelScriptVar reads the pixel payload's u value from the pixel script: the string g=_[N] takes from var _=["…",…].
func ParsePixelScriptVar(script string) (string, bool) {
	g := pixelVarIndexRe.FindStringSubmatch(script)
	i := strings.Index(script, "var _=[")
	if g == nil || i < 0 {
		return "", false
	}
	n, err := strconv.Atoi(g[1])
	if err != nil {
		return "", false
	}
	rest := script[i+len("var _=["):]
	for ; ; n-- {
		m := pixelStringRe.FindStringSubmatch(rest)
		if m == nil {
			return "", false
		}
		if n == 0 {
			s, err := strconv.Unquote(m[1])
			return s, err == nil && s != ""
		}
		rest = rest[len(m[0]):]
	}
}
