package akamai

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }

type seen struct {
	path, key, org, encoding string
	body                     map[string]string
}

type reply struct {
	status int
	body   string
}

// stub answers the calls in turn (the last reply repeats) and records them.
func stub(t *testing.T, replies ...reply) (*Client, *[]seen) {
	t.Helper()
	calls := &[]seen{}
	client, err := New(Config{NoExitZone: true, APIKey: "key", OrgKey: "org", HTTPClient: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var r io.Reader = req.Body
		if req.Header.Get("content-encoding") == "gzip" {
			zr, err := gzip.NewReader(req.Body)
			if err != nil {
				t.Fatal(err)
			}
			r = zr
		}
		data, _ := io.ReadAll(r)
		s := seen{path: req.URL.Path, key: req.Header.Get("x-api-key"), org: req.Header.Get("x-org-key"), encoding: req.Header.Get("content-encoding")}
		if err := json.Unmarshal(data, &s.body); err != nil {
			t.Fatal(err)
		}
		*calls = append(*calls, s)
		next := replies[min(len(*calls), len(replies))-1]
		return &http.Response{StatusCode: next.status, Body: io.NopCloser(strings.NewReader(next.body))}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	return client, calls
}

const okReply = `{"payload":"3;0;1;0;123;x;y","context":"ctx2","headers":{"sec-ch-ua-mobile":"?0"},"session":"sess_1","userAgent":"UA/1"}`

var scriptRequired = reply{422, `{"error":"script_required","session":"sess_1"}`}

func keys(m map[string]string) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func sensorInput() *SensorInput {
	return &SensorInput{
		Script: "script body", PageURL: "https://www.example.com/", ScriptURL: "https://www.example.com/a/b/c/d",
		IP: "203.0.113.1", AcceptLanguage: "en-US", Abck: "abck~-1~", Bmsz: "bmsz",
	}
}

func TestSensor(t *testing.T) {
	client, calls := stub(t, reply{200, okReply})
	out, err := client.GenerateSensor(context.Background(), sensorInput())
	if err != nil {
		t.Fatal(err)
	}
	got := (*calls)[0]
	want := []string{"abck", "acceptLanguage", "bmsz", "ip", "pageUrl", "script", "scriptUrl"}
	if got.path != "/v1/akamai/sensor" || got.key != "key" || got.org != "org" || !reflect.DeepEqual(keys(got.body), want) {
		t.Fatalf("call = %+v", got)
	}
	if out.Payload != "3;0;1;0;123;x;y" || out.Context != "ctx2" || out.Session != "sess_1" || out.UserAgent != "UA/1" || out.HTTPHeaders().Get("sec-ch-ua-mobile") != "?0" {
		t.Fatalf("result = %+v", out)
	}
}

func TestChain(t *testing.T) {
	for _, c := range []struct {
		name          string
		set           func(*SensorInput)
		replies       []reply
		first, second []string // the script-naming fields of each call
	}{
		{"a context is sent alone", func(in *SensorInput) { in.Context = "ctx" }, []reply{{200, okReply}}, []string{"context"}, nil},
		{"a context wins over a hash", func(in *SensorInput) { in.Context, in.ScriptHash = "ctx", "hash" }, []reply{{200, okReply}}, []string{"context"}, nil},
		{"a hash is sent for the script", func(in *SensorInput) { in.ScriptHash = "hash" }, []reply{{200, okReply}}, []string{"scriptHash"}, nil},
		{"script_required: beside the context", func(in *SensorInput) { in.Context = "ctx" }, []reply{scriptRequired, {200, okReply}}, []string{"context"}, []string{"context", "script"}},
		{"script_required: in place of the hash", func(in *SensorInput) { in.ScriptHash = "hash" }, []reply{scriptRequired, {200, okReply}}, []string{"scriptHash"}, []string{"script"}},
	} {
		client, calls := stub(t, c.replies...)
		in := sensorInput()
		c.set(in)
		if _, err := client.GenerateSensor(context.Background(), in); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var sent [][]string
		for _, call := range *calls {
			var named []string
			for _, k := range []string{"context", "script", "scriptHash"} {
				if _, ok := call.body[k]; ok {
					named = append(named, k)
				}
			}
			sent = append(sent, named)
		}
		want := [][]string{c.first}
		if c.second != nil {
			want = append(want, c.second)
		}
		if !reflect.DeepEqual(sent, want) {
			t.Fatalf("%s: sent %v, want %v", c.name, sent, want)
		}
	}
}

func TestScriptRequiredStops(t *testing.T) {
	// without the script there is nothing to send again
	client, calls := stub(t, scriptRequired)
	in := sensorInput()
	in.Script, in.Context = "", "ctx"
	if _, err := client.GenerateSensor(context.Background(), in); !IsScriptRequired(err) || len(*calls) != 1 {
		t.Fatalf("err = %v after %d calls", err, len(*calls))
	}
	// once only
	client, calls = stub(t, scriptRequired)
	in = sensorInput()
	in.Context = "ctx"
	if _, err := client.GenerateSensor(context.Background(), in); !IsScriptRequired(err) || len(*calls) != 2 {
		t.Fatalf("err = %v after %d calls", err, len(*calls))
	}
	// a first call that sent the script is not repeated, and another 422 is not script_required
	for _, r := range []reply{scriptRequired, {422, `{"error":"something else"}`}} {
		client, calls = stub(t, r)
		if _, err := client.GenerateSensor(context.Background(), sensorInput()); err == nil || len(*calls) != 1 {
			t.Fatalf("err = %v after %d calls", err, len(*calls))
		}
	}
}

func TestOtherTasks(t *testing.T) {
	ctx := context.Background()
	client, calls := stub(t, reply{200, okReply})
	if _, err := client.GenerateSBSD(ctx, &SBSDInput{
		Script: "s", PageURL: "https://e/", ScriptURL: "https://e/a?v=u", IP: "1.2.3.4", AcceptLanguage: "en", UUID: "u", O: "o~1", Session: "sess_1",
		PageHTML: "<html>", UserAgent: "UA",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.GenerateTelemetry(ctx, &TelemetryInput{
		Context: "c", PageURL: "https://e/", ScriptURL: "https://e/a", IP: "1.2.3.4", AcceptLanguage: "en", Abck: "a", Bmsz: "b", J: "j", Version: "3",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.TelemetryParams(ctx, &TelemetryParamsInput{ScriptHash: "h", PageURL: "https://e/", ScriptURL: "https://e/a"}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct {
		path string
		keys []string
	}{
		{"/v1/akamai/sbsd", []string{"acceptLanguage", "ip", "o", "pageHtml", "pageUrl", "script", "scriptUrl", "session", "userAgent", "uuid"}},
		{"/v1/akamai/telemetry", []string{"abck", "acceptLanguage", "bmsz", "context", "ip", "j", "pageUrl", "scriptUrl", "version"}},
		{"/v1/akamai/telemetry-params", []string{"pageUrl", "scriptHash", "scriptUrl"}},
	} {
		if got := (*calls)[i]; got.path != want.path || !reflect.DeepEqual(keys(got.body), want.keys) {
			t.Fatalf("%s: %+v", want.path, got)
		}
	}

	client, calls = stub(t, reply{200, `{"payload":"ap=true","postUrl":"https://e/akam/13/pixel_1","headers":{},"session":"s","userAgent":"UA"}`})
	out, err := client.GeneratePixel(ctx, &PixelInput{
		Script: strings.Repeat("x", 40<<10), HTMLVar: "1", ScriptURL: "https://e/akam/13/1", PageURL: "https://e/", IP: "1.2.3.4", AcceptLanguage: "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := (*calls)[0]
	if got.path != "/v1/akamai/pixel" || got.encoding != "gzip" || out.PostURL != "https://e/akam/13/pixel_1" ||
		!reflect.DeepEqual(keys(got.body), []string{"acceptLanguage", "htmlVar", "ip", "pageUrl", "script", "scriptUrl"}) {
		t.Fatalf("pixel: %s %v %+v", got.path, keys(got.body), out)
	}
}

func TestMissingInputs(t *testing.T) {
	client, calls := stub(t, reply{200, okReply})
	ctx := context.Background()
	for _, mutate := range []func(*SensorInput){
		func(in *SensorInput) { in.Script = "" },
		func(in *SensorInput) { in.PageURL = "" },
		func(in *SensorInput) { in.ScriptURL = "" },
		func(in *SensorInput) { in.IP = "" },
		func(in *SensorInput) { in.Abck = "" },
	} {
		in := sensorInput()
		mutate(in)
		if _, err := client.GenerateSensor(ctx, in); err == nil {
			t.Fatalf("accepted %+v", in)
		}
	}
	_, sbsd := client.GenerateSBSD(ctx, &SBSDInput{})
	_, telemetry := client.GenerateTelemetry(ctx, &TelemetryInput{})
	_, params := client.TelemetryParams(ctx, &TelemetryParamsInput{})
	_, pixel := client.GeneratePixel(ctx, &PixelInput{})
	_, null := client.GenerateSensor(ctx, nil)
	if sbsd == nil || telemetry == nil || params == nil || pixel == nil || null == nil || len(*calls) != 0 {
		t.Fatal("an incomplete input was sent")
	}
}

func TestRefusals(t *testing.T) {
	for status, check := range map[int]func(error) bool{
		402: IsInsufficientBalance, 403: IsSiteNotApproved, 429: IsRateLimited, 400: IsBadRequest, 501: IsNotAvailable,
	} {
		client, _ := stub(t, reply{status, `{"error":"gateway: nope"}`})
		if _, err := client.GenerateSensor(context.Background(), sensorInput()); !check(err) {
			t.Fatalf("%d: %v", status, err)
		}
	}
	client, _ := stub(t, reply{200, `{}`})
	if _, err := client.GenerateSensor(context.Background(), sensorInput()); err == nil {
		t.Fatal("a reply without a payload was accepted")
	}
}

func TestScriptHash(t *testing.T) {
	if got := ScriptHash("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal(got)
	}
}

type vectors struct {
	Chrome struct {
		Cookie, Token, Nonce string
		Timestamp            int64
		Difficulty           int
		Answers              []string
	}
	Hits []struct {
		Prefix, Answer string
		D              int
		Hit            bool
	}
	Payload struct {
		Token, Want string
		Answers     []string
	}
	Bounds     []struct{ Difficulty, Count, Answers int }
	BadCookies []string
	Challenges []struct {
		Name, Body, Provider, Token, BrandingPath, PostPath, VerifyPath string
		Difficulty, Count, WaitSeconds, Answers                         int
		Sensors                                                         bool
	}
	NotChallenges []string
	Rounds        []struct {
		Name, First, Reply string
		Next               *struct {
			Token, Provider, PostPath string
			WaitSeconds, Answers      int
		}
	}
	Pages []struct {
		Name, PageURL, HTML string
		Sensor              *SensorScript
		Sbsd                *SBSDScript
		Pixel               *PixelRefs
	}
	PixelScripts []struct {
		Name, Script string
		Want         *string
	}
}

func load(t *testing.T) vectors {
	t.Helper()
	data, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// checkPayload checks a payload the long way round, apart from the solver.
func checkPayload(t *testing.T, payload, token, cookie string, c *SecChallenge, want int) {
	t.Helper()
	if !regexp.MustCompile(`^\{"token": "` + token + `", "answers": \["0\.[0-9a-f]{1,14}"(,"0\.[0-9a-f]{1,14}")*\]\}$`).MatchString(payload) {
		t.Fatalf("payload is not spaced like the script's: %s", payload)
	}
	var p struct{ Answers []string }
	if err := json.Unmarshal([]byte(payload), &p); err != nil || len(p.Answers) != want {
		t.Fatalf("answers = %d, want %d (%v)", len(p.Answers), want, err)
	}
	sec, _, _ := strings.Cut(cookie, "~")
	for i, a := range p.Answers {
		d := c.Difficulty + i
		sum := sha256.Sum256([]byte(sec + strconv.FormatInt(c.Timestamp, 10) + c.Nonce + strconv.Itoa(d) + a))
		if new(big.Int).Mod(new(big.Int).SetBytes(sum[:]), big.NewInt(int64(d))).Sign() != 0 {
			t.Fatalf("answer %d %q does not solve", i, a)
		}
	}
}

func TestProofOfWorkVectors(t *testing.T) {
	v := load(t)
	sec, _, _ := strings.Cut(v.Chrome.Cookie, "~")
	prefix := sec + strconv.FormatInt(v.Chrome.Timestamp, 10) + v.Chrome.Nonce
	for i, a := range v.Chrome.Answers {
		d := v.Chrome.Difficulty + i
		if !powHit([]byte(prefix+strconv.Itoa(d)+a), d) {
			t.Fatalf("the browser's answer %d %q does not pass", i, a)
		}
	}
	for _, h := range v.Hits {
		if got := powHit([]byte(h.Prefix+strconv.Itoa(h.D)+h.Answer), h.D); got != h.Hit {
			t.Fatalf("hit(%q, %d, %q) = %v", h.Prefix, h.D, h.Answer, got)
		}
	}
	if got := powPayload(v.Payload.Token, v.Payload.Answers); got != v.Payload.Want {
		t.Fatalf("payload = %s", got)
	}
	for _, b := range v.Bounds {
		got, err := answerCount(b.Difficulty, b.Count)
		if got != b.Answers || (err != nil) != (b.Answers == 0) {
			t.Fatalf("answerCount(%d, %d) = %d, %v", b.Difficulty, b.Count, got, err)
		}
	}
}

func TestSecChallengeVectors(t *testing.T) {
	v := load(t)
	ctx := context.Background()
	for _, want := range v.Challenges {
		c, err := ParseSecChallenge([]byte(want.Body))
		if err != nil || c.Provider != want.Provider || c.Token != want.Token || c.Difficulty != want.Difficulty || c.Count != want.Count {
			t.Fatalf("%s: %+v %v", want.Name, c, err)
		}
		step, err := c.Solve(ctx, v.Chrome.Cookie)
		if err != nil {
			t.Fatalf("%s: %v", want.Name, err)
		}
		if step.Provider != want.Provider || step.WaitSeconds != want.WaitSeconds || step.BrandingPath != want.BrandingPath ||
			step.PostPath != want.PostPath || step.VerifyPath != want.VerifyPath || step.Sensors != want.Sensors {
			t.Fatalf("%s: %+v", want.Name, step)
		}
		if want.Answers == 0 {
			if step.Payload != "" {
				t.Fatalf("%s: a payload: %s", want.Name, step.Payload)
			}
			continue
		}
		checkPayload(t, step.Payload, want.Token, v.Chrome.Cookie, c, want.Answers)
	}
	for _, body := range v.NotChallenges {
		if c, err := ParseSecChallenge([]byte(body)); err == nil {
			t.Fatalf("%q parsed as a challenge: %+v", body, c)
		}
	}
	for _, round := range v.Rounds {
		first, err := ParseSecChallenge([]byte(round.First))
		if err != nil {
			t.Fatal(err)
		}
		next, ok := first.NextRound([]byte(round.Reply))
		if ok != (round.Next != nil) {
			t.Fatalf("%s: ok = %v", round.Name, ok)
		}
		if !ok {
			continue
		}
		step, err := next.Solve(ctx, v.Chrome.Cookie)
		if err != nil || next.Token != round.Next.Token || step.Provider != round.Next.Provider || step.PostPath != round.Next.PostPath || step.WaitSeconds != round.Next.WaitSeconds {
			t.Fatalf("%s: %+v %+v %v", round.Name, next, step, err)
		}
		checkPayload(t, step.Payload, round.Next.Token, v.Chrome.Cookie, next, round.Next.Answers)
	}
}

func TestSecCptRefusesBadInput(t *testing.T) {
	v := load(t)
	ctx := context.Background()
	c, err := ParseSecChallenge([]byte(v.Challenges[0].Body))
	if err != nil {
		t.Fatal(err)
	}
	for _, cookie := range v.BadCookies {
		if _, err := c.Solve(ctx, cookie); err == nil {
			t.Fatalf("cookie %q accepted", cookie)
		}
	}
	for _, mutate := range []func(*SecChallenge){
		func(c *SecChallenge) { c.Token = "" },
		func(c *SecChallenge) { c.Nonce = "" },
		func(c *SecChallenge) { c.Timestamp = 0 },
		func(c *SecChallenge) { c.Difficulty = 1 << 40 },
		func(c *SecChallenge) { c.Provider = "" },
		func(c *SecChallenge) { c.Provider = "x&y" },
	} {
		bad := *c
		mutate(&bad)
		if _, err := bad.Solve(ctx, v.Chrome.Cookie); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Solve(done, v.Chrome.Cookie); err != context.Canceled {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestMathRandomShape(t *testing.T) {
	longest := 0
	for range 2000 {
		a := string(appendMathRandom(nil))
		if !regexp.MustCompile(`^0\.[0-9a-f]{0,13}[1-9a-f]$`).MatchString(a) {
			t.Fatalf("not a Math.random().toString(16): %q", a)
		}
		// 53 bits: a 14th hex digit can only be 8.
		if len(a) == 16 && a[15] != '8' {
			t.Fatalf("more than 53 bits: %q", a)
		}
		longest = max(longest, len(a))
	}
	if longest != 16 {
		t.Fatalf("longest = %d", longest)
	}
}

func TestPageVectors(t *testing.T) {
	v := load(t)
	for _, p := range v.Pages {
		sensor, ok := ParseSensorScript(p.HTML, p.PageURL)
		if ok != (p.Sensor != nil) || ok && sensor != *p.Sensor {
			t.Fatalf("%s: sensor %+v %v", p.Name, sensor, ok)
		}
		sbsd, ok := ParseSBSDScript(p.HTML, p.PageURL)
		if ok != (p.Sbsd != nil) || ok && sbsd != *p.Sbsd {
			t.Fatalf("%s: sbsd %+v %v", p.Name, sbsd, ok)
		}
		pixel, ok := ParsePixel(p.HTML, p.PageURL)
		if ok != (p.Pixel != nil) || ok && pixel != *p.Pixel {
			t.Fatalf("%s: pixel %+v %v", p.Name, pixel, ok)
		}
	}
	for _, p := range v.PixelScripts {
		got, ok := ParsePixelScriptVar(p.Script)
		if ok != (p.Want != nil) || ok && got != *p.Want {
			t.Fatalf("%s: %q %v", p.Name, got, ok)
		}
	}
}

// A call without a Timezone reports the zone its IP is in; a given one is sent as it is; a place nothing can name sends none.
func TestCallsReportTheZoneOfTheirIP(t *testing.T) {
	client, calls := stub(t, reply{200, okReply}, reply{200, okReply}, reply{200, okReply}, scriptRequired, reply{200, okReply},
		reply{200, `{"payload":"p","postUrl":"https://e/akam/13/pixel_1"}`}, reply{200, okReply})
	var asked []string
	client.exitZone = func(_ context.Context, ip string) string {
		asked = append(asked, ip)
		if ip == "203.0.113.1" {
			return "Europe/London"
		}
		return ""
	}
	ctx := context.Background()
	in := sensorInput()
	if _, err := client.GenerateSensor(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.Timezone = "Asia/Tokyo"
	if _, err := client.GenerateSensor(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.Timezone, in.IP = "", "198.51.100.7"
	if _, err := client.GenerateSensor(ctx, in); err != nil {
		t.Fatal(err)
	}
	// The resend with the script keeps the zone.
	in.IP, in.Context = "203.0.113.1", "ctx"
	if _, err := client.GenerateSensor(ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, err := client.GeneratePixel(ctx, &PixelInput{Script: "s", HTMLVar: "1", ScriptURL: "https://e/akam/13/1", PageURL: "https://e/", IP: "203.0.113.1", AcceptLanguage: "en"}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.TelemetryParams(ctx, &TelemetryParamsInput{Script: "s", PageURL: "https://e/", ScriptURL: "https://e/a"}); err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, c := range *calls {
		got = append(got, c.body["timezone"])
	}
	want := []string{"Europe/London", "Asia/Tokyo", "", "Europe/London", "Europe/London", "Europe/London", ""}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("zones %q, want %q", got, want)
	}
	// Once per call that posts from an address and was given no zone; the resend asks nothing again.
	if want := []string{"203.0.113.1", "198.51.100.7", "203.0.113.1", "203.0.113.1"}; !reflect.DeepEqual(asked, want) {
		t.Fatalf("asked %q, want %q", asked, want)
	}
}
