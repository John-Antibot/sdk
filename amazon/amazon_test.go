package amazon

import (
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }

type seen struct {
	path, key, org, encoding string
	body                     map[string]json.RawMessage
}

type reply struct {
	status int
	body   string
}

// stub answers the calls in turn (the last reply repeats) and records them.
func stub(t *testing.T, replies ...reply) (*Client, *[]seen) {
	t.Helper()
	calls := &[]seen{}
	client, err := New(Config{APIKey: "key", OrgKey: "org", HTTPClient: roundTripFunc(func(req *http.Request) (*http.Response, error) {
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

const metadataReply = `{"metadata1":"ECdITeCs:abc","waitMs":4120,"session":"acct-17","headers":{"sec-ch-ua-mobile":"?0"}}`
const wafReply = `{"path":"mp_verify","contentType":"multipart/form-data; boundary=x","body":"LS14DQo=","waitMs":900,"session":"acct-17","headers":{"dpr":"2"}}`

var scriptRequired = reply{422, `{"error":"script_required","session":"acct-17"}`}

func keys(m map[string]json.RawMessage) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func metadataInput() MetadataInput {
	return MetadataInput{Script: "fwcim", PageURL: "https://www.example.com/ap/signin"}
}

func wafInput() WAFInput {
	return WAFInput{
		PageURL: "https://www.example.com/", Script: "challenge", Goku: Goku{Key: "k", IV: "i", Context: "c"},
		Inputs: json.RawMessage(`{"challenge":{"input":"x","region":"us-east-1"},"difficulty":1}`),
	}
}

func TestMetadata(t *testing.T) {
	client, calls := stub(t, reply{200, metadataReply})
	out, err := client.Metadata(context.Background(), MetadataInput{
		Session: "acct-17", UserAgent: "UA", Timezone: "America/Los_Angeles", PageURL: "https://www.example.com/ap/signin",
		Referrer: "https://www.example.com/", Script: "fwcim", Scripts: Scripts{URLs: []string{"https://m.example.com/a.js"}, InlineHashes: []int32{-314038750}},
		Fields:   []Field{{ID: "ap_email_login", Length: 16, Checksum: "616DF5A1"}, {ID: "ap_otp_code", Type: "tel", Length: 6}, {ID: "auth-credential-autofill-hint"}},
		LoadedAt: time.UnixMilli(1798257113880),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := (*calls)[0]
	want := []string{"fields", "loadedAt", "pageUrl", "referrer", "script", "scripts", "session", "timezone", "userAgent"}
	if got.path != "/v1/amazon/metadata" || got.key != "key" || got.org != "org" || !reflect.DeepEqual(keys(got.body), want) {
		t.Fatalf("call = %s %v", got.path, keys(got.body))
	}
	if string(got.body["loadedAt"]) != "1798257113880" || string(got.body["scripts"]) != `{"urls":["https://m.example.com/a.js"],"inlineHashes":[-314038750]}` {
		t.Fatalf("loadedAt = %s scripts = %s", got.body["loadedAt"], got.body["scripts"])
	}
	wantFields := `[{"id":"ap_email_login","length":16,"checksum":"616DF5A1"},{"id":"ap_otp_code","type":"tel","length":6},{"id":"auth-credential-autofill-hint","length":0}]`
	if string(got.body["fields"]) != wantFields {
		t.Fatalf("fields = %s", got.body["fields"])
	}
	if out.Metadata1 != "ECdITeCs:abc" || out.WaitMs != 4120 || out.Session != "acct-17" || out.Headers["sec-ch-ua-mobile"] != "?0" {
		t.Fatalf("result = %+v", out)
	}
}

func TestMetadataEmptyLists(t *testing.T) {
	client, calls := stub(t, reply{200, metadataReply})
	if _, err := client.Metadata(context.Background(), metadataInput()); err != nil {
		t.Fatal(err)
	}
	got := (*calls)[0].body
	if string(got["fields"]) != `[]` || string(got["scripts"]) != `{"urls":[],"inlineHashes":[]}` || got["loadedAt"] != nil {
		t.Fatalf("fields = %s scripts = %s loadedAt = %s", got["fields"], got["scripts"], got["loadedAt"])
	}
}

func TestWAF(t *testing.T) {
	client, calls := stub(t, reply{200, wafReply})
	out, err := client.WAF(context.Background(), wafInput())
	if err != nil {
		t.Fatal(err)
	}
	got := (*calls)[0]
	want := []string{"goku", "inputs", "pageUrl", "script"}
	if got.path != "/v1/amazon/waf" || !reflect.DeepEqual(keys(got.body), want) || string(got.body["goku"]) != `{"key":"k","iv":"i","context":"c"}` {
		t.Fatalf("call = %s %v %s", got.path, keys(got.body), got.body["goku"])
	}
	if out.Path != "mp_verify" || string(out.Body) != "--x\r\n" || out.ContentType != "multipart/form-data; boundary=x" || out.WaitMs != 900 || out.Headers["dpr"] != "2" {
		t.Fatalf("result = %+v", out)
	}
}

func TestRXC(t *testing.T) {
	ctx := context.Background()
	client, calls := stub(t, reply{200, `{"url":"https://www.example.com/next?__rxc=a","waitMs":300,"session":"acct-17"}`})
	out, err := client.RXC(ctx, RXCInput{Session: "acct-17", UserAgent: "UA", PageURL: "https://www.example.com/nojavascript", Script: "rx"})
	if err != nil {
		t.Fatal(err)
	}
	got := (*calls)[0]
	if want := []string{"pageUrl", "script", "session", "userAgent"}; got.path != "/v1/amazon/rxc" || !reflect.DeepEqual(keys(got.body), want) {
		t.Fatalf("call = %s %v", got.path, keys(got.body))
	}
	if *out != (RXCResult{URL: "https://www.example.com/next?__rxc=a", WaitMs: 300, Session: "acct-17"}) {
		t.Fatalf("result = %+v", out)
	}
	for _, in := range []RXCInput{{Script: "rx"}, {PageURL: "https://e/"}} {
		if _, err := client.RXC(ctx, in); err == nil || len(*calls) != 1 {
			t.Fatalf("rxc %+v passed", in)
		}
	}
	// A page that runs the check itself sends its key and zone, and gets its cookie's value.
	client, calls = stub(t, reply{200, `{"value":"AAB","waitMs":1200,"session":"acct-17"}`})
	out, err = client.RXC(ctx, RXCInput{
		Session: "acct-17", UserAgent: "UA", Timezone: "America/Los_Angeles", IP: "203.0.113.1",
		PageURL: "https://www.example.com/ax/claim", Key: "9f3a01c2", Script: "rx",
	})
	if err != nil {
		t.Fatal(err)
	}
	got = (*calls)[0]
	if want := []string{"ip", "key", "pageUrl", "script", "session", "timezone", "userAgent"}; !reflect.DeepEqual(keys(got.body), want) {
		t.Fatalf("call = %v", keys(got.body))
	}
	if string(got.body["key"]) != `"9f3a01c2"` || *out != (RXCResult{Value: "AAB", WaitMs: 1200, Session: "acct-17"}) {
		t.Fatalf("key = %s result = %+v", got.body["key"], out)
	}
	client, _ = stub(t, reply{422, `{"error":"script_unsupported"}`})
	if _, err := client.RXC(ctx, RXCInput{PageURL: "https://e/", Script: "rx"}); !IsScriptUnsupported(err) || IsScriptRequired(err) {
		t.Fatalf("err = %v", err)
	}
	client, _ = stub(t, reply{200, `{"waitMs":1}`})
	if _, err := client.RXC(ctx, RXCInput{PageURL: "https://e/", Script: "rx"}); err == nil {
		t.Fatal("an empty answer passed")
	}
}

func TestRXCWithCMC(t *testing.T) {
	ctx := context.Background()
	const rid = "ABCDEFGHIJ0123456789"
	blank := []byte("time1|" + strings.Repeat("\x00", 20) + "|rest")
	client, calls := stub(t, reply{200, `{"value":"AAB","cmc":"` + base64.StdEncoding.EncodeToString(blank) + `","waitMs":4000,"session":"s"}`})
	page := CMC{Key: "9f3a01c2", RequestID: rid, PageType: "Detail", OpenMs: 4000, Previous: "held"}
	in := RXCInput{PageURL: "https://e/", Script: "rx", CMC: &page}
	out, err := client.RXC(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	// The request id and the cookie held stay here.
	if got := string((*calls)[0].body["cmc"]); got != `{"key":"9f3a01c2","pageType":"Detail","openMs":4000,"had":true}` {
		t.Fatalf("cmc sent = %s", got)
	}
	if want := base64.StdEncoding.EncodeToString([]byte("time1|" + rid + "|rest")); out.CMC != want {
		t.Fatalf("cmc = %q", out.CMC)
	}
	// The order list sets no rxc, and a page left at once keeps the cmc held.
	client, calls = stub(t, reply{200, `{"noValue":true,"waitMs":900,"session":"s"}`})
	page.Previous, page.PageType, page.OpenMs = "held", "", 0
	if out, err = client.RXC(ctx, in); err != nil || out.CMC != "held" || !out.NoValue || out.Value != "" {
		t.Fatal(out, err)
	}
	if got := string((*calls)[0].body["cmc"]); got != `{"key":"9f3a01c2","had":true}` {
		t.Fatalf("cmc sent = %s", got)
	}
	page.RequestID = "short"
	if _, err := client.RXC(ctx, in); err == nil || len(*calls) != 1 {
		t.Fatal("a request id that is none passed")
	}
	client, _ = stub(t, reply{200, `{"value":"AAB","cmc":"AAAA","waitMs":1,"session":"s"}`})
	page.RequestID = rid
	if _, err := client.RXC(ctx, in); err == nil {
		t.Fatal("a cmc too short passed")
	}
}

// named lists how each call named its script.
func named(calls []seen) (out []string) {
	for _, c := range calls {
		var how []string
		for _, k := range []string{"script", "scriptHash"} {
			if _, ok := c.body[k]; ok {
				how = append(how, k)
			}
		}
		out = append(out, strings.Join(how, "+"))
	}
	return out
}

func TestScriptIsSentOnce(t *testing.T) {
	ctx := context.Background()
	client, calls := stub(t, reply{200, metadataReply}, reply{200, metadataReply}, scriptRequired, reply{200, metadataReply})
	for range 3 {
		if _, err := client.Metadata(ctx, metadataInput()); err != nil {
			t.Fatal(err)
		}
	}
	// The second call knows the service holds it; the third is told it no longer does, and sends it again.
	if got, want := named(*calls), []string{"script", "scriptHash", "scriptHash", "script"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sent %v, want %v", got, want)
	}
	if hash := string((*calls)[1].body["scriptHash"]); hash != `"`+ScriptHash("fwcim")+`"` {
		t.Fatalf("hash = %s", hash)
	}
}

func TestScriptRequired(t *testing.T) {
	ctx := context.Background()
	// A hash of the caller's own is answered once with the script.
	client, calls := stub(t, scriptRequired, reply{200, wafReply})
	in := wafInput()
	in.ScriptHash = "ab"
	if _, err := client.WAF(ctx, in); err != nil {
		t.Fatal(err)
	}
	if got, want := named(*calls), []string{"scriptHash", "script"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sent %v, want %v", got, want)
	}
	// Without the script there is nothing to send again.
	client, calls = stub(t, scriptRequired)
	in.Script = ""
	if _, err := client.WAF(ctx, in); !IsScriptRequired(err) || len(*calls) != 1 {
		t.Fatalf("err = %v after %d calls", err, len(*calls))
	}
	// Once only, and a first call that sent the script is not repeated.
	client, calls = stub(t, scriptRequired)
	in = wafInput()
	in.ScriptHash = "ab"
	if _, err := client.WAF(ctx, in); !IsScriptRequired(err) || len(*calls) != 2 {
		t.Fatalf("err = %v after %d calls", err, len(*calls))
	}
	client, calls = stub(t, scriptRequired)
	if _, err := client.WAF(ctx, wafInput()); !IsScriptRequired(err) || len(*calls) != 1 {
		t.Fatalf("err = %v after %d calls", err, len(*calls))
	}
}

func TestLargeScriptIsCompressed(t *testing.T) {
	client, calls := stub(t, reply{200, wafReply})
	in := wafInput()
	in.Script = strings.Repeat("x", 40<<10)
	if _, err := client.WAF(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if got := (*calls)[0]; got.encoding != "gzip" {
		t.Fatalf("encoding = %q", got.encoding)
	}
}

func TestMissingInputs(t *testing.T) {
	ctx := context.Background()
	client, calls := stub(t, reply{200, metadataReply})
	for _, in := range []MetadataInput{{Script: "s"}, {PageURL: "https://e/"}} {
		if _, err := client.Metadata(ctx, in); err == nil {
			t.Fatalf("metadata %+v passed", in)
		}
	}
	for _, drop := range []func(*WAFInput){
		func(in *WAFInput) { in.PageURL = "" }, func(in *WAFInput) { in.Script = "" }, func(in *WAFInput) { in.Goku.Context = "" },
		func(in *WAFInput) { in.Inputs = nil },
	} {
		in := wafInput()
		drop(&in)
		if _, err := client.WAF(ctx, in); err == nil {
			t.Fatalf("waf %+v passed", in)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("%d calls were sent", len(*calls))
	}
}

func TestRefusals(t *testing.T) {
	ctx := context.Background()
	for status, is := range map[int]func(error) bool{
		400: IsBadRequest, 402: IsInsufficientBalance, 403: IsSiteNotApproved, 429: IsRateLimited, 501: IsNotAvailable,
	} {
		client, _ := stub(t, reply{status, `{"error":"no"}`})
		if _, err := client.Metadata(ctx, metadataInput()); !is(err) || err.Error() != "amazon: HTTP "+strconv.Itoa(status)+": no" {
			t.Fatalf("%d: %v", status, err)
		}
	}
	client, _ := stub(t, reply{422, `{"error":"challenge_unsupported"}`})
	if _, err := client.WAF(ctx, wafInput()); !IsChallengeUnsupported(err) || IsScriptRequired(err) {
		t.Fatalf("err = %v", err)
	}
	client, _ = stub(t, reply{200, `{}`})
	if _, err := client.Metadata(ctx, metadataInput()); err == nil {
		t.Fatal("an empty answer passed")
	}
	if _, err := client.WAF(ctx, wafInput()); err == nil {
		t.Fatal("an empty answer passed")
	}
}
