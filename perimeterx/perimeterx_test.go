package perimeterx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func serve(t *testing.T, handle func(n int, method, path string, body map[string]any, w http.ResponseWriter)) *Client {
	t.Helper()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if r.Header.Get("x-api-key") != "key" {
			t.Errorf("%s %s key=%q", r.Method, r.URL.Path, r.Header.Get("x-api-key"))
		}
		var body map[string]any
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Error(err)
			}
		}
		handle(n, r.Method, r.URL.RequestURI(), body, w)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{Endpoint: srv.URL, APIKey: "key"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const resultJSON = `{"task":"sensor","cookies":{"_px3":"earned","_pxvid":"v"},"userAgent":"UA","headers":{"sec-ch-ua-platform":"\"macOS\""},"session":"s1"}`

func TestSolveSensorSubmitsPollsAndReturnsResult(t *testing.T) {
	submitted := false
	c := serve(t, func(n int, method, path string, body map[string]any, w http.ResponseWriter) {
		switch {
		case n == 1 && method == "POST" && path == "/sensor":
			submitted = body["pageUrl"] == "https://shop.example.com/" && body["proxy"] == "http://user:pass@8.8.8.8:1080" &&
				body["script"] == nil && body["answers"] == nil && body["cookies"].(map[string]any)["a"] == "b" && body["timeoutMs"] == float64(60000) && body["session"] == "s1"
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"id":"job_1","state":"queued"}`)
		case method == "GET" && path == "/jobs/job_1?wait=25":
			_, _ = io.WriteString(w, `{"id":"job_1","state":"done","task":"sensor","result":`+resultJSON+`}`)
		default:
			t.Errorf("unexpected %d %s %s %v", n, method, path, body)
			w.WriteHeader(400)
		}
	})
	got, err := c.SolveSensor(context.Background(), &SensorInput{
		PageURL: "https://shop.example.com/", Proxy: "http://user:pass@8.8.8.8:1080", Session: "s1", Timeout: time.Minute, Cookies: map[string]string{"a": "b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !submitted {
		t.Error("the submitted body was not what a sensor job takes")
	}
	if got.PX3() != "earned" || got.UserAgent != "UA" || got.Headers["sec-ch-ua-platform"] != `"macOS"` || got.Session != "s1" {
		t.Fatalf("result = %+v", got)
	}
}

func TestSubmitCaptchaAndWait(t *testing.T) {
	c := serve(t, func(n int, method, path string, body map[string]any, w http.ResponseWriter) {
		switch n {
		case 1:
			if path != "/captcha" || body["scriptUrl"] != "https://site/captcha.js?u=1" {
				t.Errorf("submit %s %v", path, body)
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"id":"job_2","state":"queued"}`)
		case 2:
			_, _ = io.WriteString(w, `{"id":"job_2","state":"running","task":"captcha"}`)
		default:
			_, _ = io.WriteString(w, `{"id":"job_2","state":"done","task":"captcha","result":{"task":"captcha","cookies":{"_px3":"x"},"userAgent":"UA"}}`)
		}
	})
	job, err := c.SubmitCaptcha(context.Background(), &CaptchaInput{PageURL: "https://site/blocked", Proxy: "8.8.8.8:1080", ScriptURL: "https://site/captcha.js?u=1"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Wait(context.Background(), job)
	if err != nil || res.Cookies["_px3"] != "x" {
		t.Fatalf("res = %+v err = %v", res, err)
	}
}

func TestJobFailuresAndInputChecks(t *testing.T) {
	c := serve(t, func(n int, method, path string, body map[string]any, w http.ResponseWriter) {
		if method == "POST" {
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"id":"job_f","state":"queued"}`)
		} else {
			_, _ = io.WriteString(w, `{"id":"job_f","state":"failed","task":"sensor","error":"the sensor chain ended without _px3"}`)
		}
	})
	job, err := c.SubmitSensor(context.Background(), &SensorInput{PageURL: "https://site/", Proxy: "8.8.8.8:1080"})
	if err != nil {
		t.Fatal(err)
	}
	err = func() error { _, e := c.Wait(context.Background(), job); return e }()
	var je *JobError
	if !errors.As(err, &je) || je.State != StateFailed || !stringsContains(err.Error(), "_px3") {
		t.Fatalf("err = %v", err)
	}
	if _, err := c.SubmitSensor(context.Background(), &SensorInput{PageURL: "https://site/"}); err == nil {
		t.Error("a sensor without a proxy was sent")
	}
}

func TestAPIErrorKinds(t *testing.T) {
	c := serve(t, func(n int, method, path string, body map[string]any, w http.ResponseWriter) {
		w.WriteHeader(402)
		_, _ = io.WriteString(w, `{"error":"no balance"}`)
	})
	_, err := c.SubmitSensor(context.Background(), &SensorInput{PageURL: "https://site/", Proxy: "8.8.8.8:1080"})
	if !IsInsufficientBalance(err) || !stringsContains(err.Error(), "no balance") {
		t.Fatalf("err = %v", err)
	}
}

func stringsContains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
