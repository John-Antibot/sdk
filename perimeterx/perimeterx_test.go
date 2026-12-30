package perimeterx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
)

func serve(t *testing.T, handle func(n int, path string, body map[string]any) (int, string)) *Client {
	t.Helper()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if r.Method != http.MethodPost || r.Header.Get("x-api-key") != "key" {
			t.Errorf("%s %s key=%q", r.Method, r.URL.Path, r.Header.Get("x-api-key"))
		}
		var body map[string]any
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Error(err)
			}
		}
		status, reply := handle(n, r.URL.RequestURI(), body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{Endpoint: srv.URL, APIKey: "key"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func keys(body map[string]any) string {
	out := make([]string, 0, len(body))
	for k := range body {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func input() *RoundInput {
	return &RoundInput{
		Script: "SCRIPT", PageURL: "https://shop.example.com/", ScriptURL: "https://shop.example.com/px/PXAPP/init.js",
		IP: "203.0.113.9", AcceptLanguage: "en-US",
	}
}

const roundReply = `{"context":"next","done":false,"suspended":true,"appId":"PXAPP","userAgent":"UA","session":"s1","headers":{"sec-ch-ua-mobile":"?0"},
"cookies":{"_pxvid":"v"},"requests":[{"id":"r1","n":1,"role":"collector","kind":"xhr","method":"POST","url":"https://c.example.net/api/v2/collector","body":"payload=A","atMs":16,"await":true}]}`

func TestSensorSendsTheRound(t *testing.T) {
	c := serve(t, func(n int, path string, body map[string]any) (int, string) {
		if path != "/sensor" || keys(body) != "acceptLanguage,ip,pageUrl,script,scriptUrl" || body["script"] != "SCRIPT" {
			t.Errorf("%s %v", path, body)
		}
		return 200, roundReply
	})
	got, err := c.Sensor(context.Background(), input())
	if err != nil {
		t.Fatal(err)
	}
	r := got.Requests[0]
	if !got.Suspended || got.Done || got.Context != "next" || got.AppID != "PXAPP" || got.Session != "s1" || got.Cookies["_pxvid"] != "v" ||
		len(got.Requests) != 1 || r.N != 1 || r.Role != "collector" || !r.Await || r.AtMs != 16 || r.Body != "payload=A" {
		t.Fatalf("%+v", got)
	}
}

func TestCaptchaUsesItsOwnRoute(t *testing.T) {
	in := input()
	in.ScriptURL = "https://captcha.example.net/PXAPP/captcha.js?a=c&u=uuid-1&v=vid-1&m=0"
	in.UUID = "uuid-1"
	c := serve(t, func(n int, path string, body map[string]any) (int, string) {
		if path != "/captcha" || body["uuid"] != "uuid-1" {
			t.Errorf("%s %v", path, body)
		}
		return 200, `{"context":"c1","done":true,"requests":[]}`
	})
	got, err := c.Captcha(context.Background(), in)
	if err != nil || !got.Done || got.Context != "c1" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestAnswersAreSentAsGiven(t *testing.T) {
	zero, three := 0, 3
	in := input()
	in.Context, in.DwellMs = "ctx", 15000
	in.Answers = []Answer{
		{N: &zero, Status: 200, Body: `{"do":null}`, ContentType: "application/json"},
		{N: &three},
		{URL: "https://c.example.net/main.min.js", Body: "JS"},
	}
	c := serve(t, func(n int, path string, body map[string]any) (int, string) {
		raw, _ := json.Marshal(body["answers"])
		want := `[{"body":"{\"do\":null}","contentType":"application/json","n":0,"status":200},{"body":"","n":3},{"body":"JS","url":"https://c.example.net/main.min.js"}]`
		if string(raw) != want || body["dwellMs"] != float64(15000) {
			t.Errorf("answers %s dwellMs %v", raw, body["dwellMs"])
		}
		return 200, roundReply
	})
	if _, err := c.Sensor(context.Background(), in); err != nil {
		t.Fatal(err)
	}
}

func TestTheScriptIsNamedByContextThenHashThenBody(t *testing.T) {
	var sent []map[string]any
	c := serve(t, func(n int, path string, body map[string]any) (int, string) {
		sent = append(sent, body)
		return 200, roundReply
	})
	for _, in := range []*RoundInput{
		{Script: "S", ScriptHash: "H", Context: "ctx"},
		{Script: "S", ScriptHash: "H"},
		{Script: "S"},
		{ScriptHash: "H"},
	} {
		in.PageURL, in.ScriptURL, in.IP, in.AcceptLanguage = "https://shop.example.com/", "https://shop.example.com/px/PXAPP/init.js", "203.0.113.9", "en-US"
		if _, err := c.Sensor(context.Background(), in); err != nil {
			t.Fatal(err)
		}
	}
	got := []string{}
	for _, b := range sent {
		got = append(got, strings.Join([]string{str(b["context"]), str(b["scriptHash"]), str(b["script"])}, "|"))
	}
	if want := []string{"ctx||", "|H|", "||S", "|H|"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("%q", got)
	}
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func TestTheScriptIsSentOnlyWhenAsked(t *testing.T) {
	for _, hash := range []string{"", "HASH"} {
		in := input()
		in.Context, in.ScriptHash = "ctx", hash
		c := serve(t, func(n int, path string, body map[string]any) (int, string) {
			if n == 1 {
				if _, sent := body["script"]; sent || body["context"] != "ctx" || body["scriptHash"] != nil {
					t.Errorf("first %v", body)
				}
				return 422, `{"error":"script_required"}`
			}
			if body["script"] != "SCRIPT" || body["context"] != "ctx" || body["scriptHash"] != nil {
				t.Errorf("resend %v", body)
			}
			return 200, roundReply
		})
		if out, err := c.Sensor(context.Background(), in); err != nil || out.Context != "next" {
			t.Fatalf("%+v %v", out, err)
		}
		if in.Script != "SCRIPT" || in.ScriptHash != hash {
			t.Fatal("the input was changed")
		}
	}
}

func TestScriptRequiredIsAskedOnce(t *testing.T) {
	calls := 0
	c := serve(t, func(int, string, map[string]any) (int, string) {
		calls++
		return 422, `{"error":"script_required"}`
	})
	_, err := c.Sensor(context.Background(), input()) // the body is already sent: nothing more to add
	if !IsScriptRequired(err) || calls != 1 {
		t.Fatalf("%d %v", calls, err)
	}
	in := input()
	in.Context, calls = "ctx", 0
	_, err = c.Captcha(context.Background(), in) // a 422 that the script does not cure
	if !IsScriptRequired(err) || calls != 2 {
		t.Fatalf("%d %v", calls, err)
	}
}

func TestTheReplyNeedsAContext(t *testing.T) {
	c := serve(t, func(int, string, map[string]any) (int, string) { return 200, `{"done":true,"requests":[]}` })
	if _, err := c.Sensor(context.Background(), input()); err == nil || !strings.Contains(err.Error(), "context") {
		t.Fatal(err)
	}
}

func TestInputIsChecked(t *testing.T) {
	c := serve(t, func(int, string, map[string]any) (int, string) {
		t.Error("a call was sent")
		return 500, ""
	})
	for name, mut := range map[string]func(*RoundInput){
		"script":         func(in *RoundInput) { in.Script = "" },
		"pageUrl":        func(in *RoundInput) { in.PageURL = "" },
		"scriptUrl":      func(in *RoundInput) { in.ScriptURL = "" },
		"ip":             func(in *RoundInput) { in.IP = "" },
		"acceptLanguage": func(in *RoundInput) { in.AcceptLanguage = "" },
	} {
		in := input()
		mut(in)
		if _, err := c.Sensor(context.Background(), in); err == nil || !strings.Contains(err.Error(), "perimeterx:") {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := c.Captcha(context.Background(), in); err == nil {
			t.Errorf("captcha %s", name)
		}
	}
}

func TestErrorsAreMapped(t *testing.T) {
	for status, check := range map[int]func(error) bool{
		400: IsBadRequest, 402: IsInsufficientBalance, 403: IsSiteNotApproved, 429: IsRateLimited, 501: IsNotAvailable,
	} {
		c := serve(t, func(int, string, map[string]any) (int, string) { return status, `{"error":"no"}` })
		_, err := c.Sensor(context.Background(), input())
		var api *APIError
		if err == nil || !check(err) || !strings.Contains(err.Error(), "no") || !errors.As(err, &api) || api.StatusCode != status {
			t.Errorf("%d: %v", status, err)
		}
		if IsScriptRequired(err) {
			t.Errorf("%d is not script_required", status)
		}
	}
	c := serve(t, func(int, string, map[string]any) (int, string) { return 502, "bad gateway" })
	_, err := c.Captcha(context.Background(), input())
	if err == nil || !strings.Contains(err.Error(), "HTTP 502: bad gateway") {
		t.Fatal(err)
	}
}

func TestScriptHeadersAndAnswerHeadersAreSent(t *testing.T) {
	in := input()
	in.ScriptHeaders = map[string]string{"server-timing": `timings;desc="S";dur=1`}
	in.SessionStorage = map[string]string{"k": "v"}
	zero := 0
	in.Context = "ctx"
	in.Answers = []Answer{{N: &zero, Status: 200, Body: "ok", Headers: map[string]string{"x-served-by": "Fastly-CG"}}}
	c := serve(t, func(n int, path string, body map[string]any) (int, string) {
		sh, _ := body["scriptHeaders"].(map[string]any)
		ss, _ := body["sessionStorage"].(map[string]any)
		answers, _ := body["answers"].([]any)
		a, _ := answers[0].(map[string]any)
		ah, _ := a["headers"].(map[string]any)
		if sh["server-timing"] != `timings;desc="S";dur=1` || ss["k"] != "v" || ah["x-served-by"] != "Fastly-CG" {
			t.Errorf("body %v", body)
		}
		return 200, roundReply
	})
	if _, err := c.Sensor(context.Background(), in); err != nil {
		t.Fatal(err)
	}
}

func TestLargeBodiesAreGzipped(t *testing.T) {
	var encoding string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encoding = r.Header.Get("content-encoding")
		_, _ = io.WriteString(w, `{"context":"c","done":true,"requests":[]}`)
	}))
	defer srv.Close()
	c, _ := New(Config{Endpoint: srv.URL + "/"})
	in := input()
	in.Script = strings.Repeat("x", 100<<10)
	if _, err := c.Sensor(context.Background(), in); err != nil || encoding != "gzip" {
		t.Fatalf("%q %v", encoding, err)
	}
	if c.Endpoint() != srv.URL {
		t.Fatal(c.Endpoint())
	}
}
