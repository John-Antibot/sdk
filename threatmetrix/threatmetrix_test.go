package threatmetrix

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func serve(t *testing.T, handle func(n int, path string, body map[string]any) (int, string)) *Client {
	t.Helper()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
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

func TestSolveSessionSubmitsThenPolls(t *testing.T) {
	c := serve(t, func(n int, path string, body map[string]any) (int, string) {
		switch n {
		case 1:
			if path != "/session" || body["pageUrl"] != "https://example.com/login" || len(body) != 2 {
				t.Errorf("submit %s %v", path, body)
			}
			return 202, `{"id":"job_1","state":"queued"}`
		default:
			if path != "/jobs/job_1?wait=25" {
				t.Errorf("poll %s", path)
			}
			return 200, `{"id":"job_1","state":"done","result":{"sessionId":"s","cookies":{"tmx.example.com":{"thx_guid":"g"}},"stats":{"requests":12}}}`
		}
	})
	got, err := c.SolveSession(context.Background(), &SessionInput{PageURL: "https://example.com/login", Proxy: "u:p@8.8.8.8:80"})
	if err != nil || got.SessionID != "s" || got.Cookies["tmx.example.com"]["thx_guid"] != "g" || got.Stats.Requests != 12 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestDeclinedJob(t *testing.T) {
	c := serve(t, func(int, string, map[string]any) (int, string) {
		return 202, `{"id":"job_1","state":"declined","error":"no ThreatMetrix embed"}`
	})
	_, err := c.SolveSession(context.Background(), &SessionInput{PageURL: "https://example.com/", Proxy: "8.8.8.8:80"})
	if !IsDeclined(err) {
		t.Fatal(err)
	}
}

func TestProfileSendsTheScriptOnlyWhenAsked(t *testing.T) {
	in := &ProfileInput{
		Script: "SCRIPT", Context: "ctx", PageURL: "https://example.com/login", ScriptURL: "https://tmx.example.com/a.js",
		IP: "203.0.113.9", AcceptLanguage: "en-US",
	}
	c := serve(t, func(n int, path string, body map[string]any) (int, string) {
		if n == 1 {
			if _, sent := body["script"]; sent || body["context"] != "ctx" {
				t.Errorf("first %v", body)
			}
			return 422, `{"error":"script_required"}`
		}
		if body["script"] != "SCRIPT" || body["context"] != "ctx" {
			t.Errorf("resend %v", body)
		}
		return 200, `{"context":"next","done":true,"requests":[{"method":"GET","url":"https://tmx.example.com/b","atMs":5}]}`
	})
	out, err := c.Profile(context.Background(), in)
	if err != nil || !out.Done || len(out.Requests) != 1 || out.Requests[0].AtMs != 5 {
		t.Fatalf("%+v %v", out, err)
	}
	if in.Script != "SCRIPT" {
		t.Fatal("the input was changed")
	}
}
