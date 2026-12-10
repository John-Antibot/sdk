package flow

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/John-Antibot/sdk/datadome"
)

// exitTransport is a Transport that answers the geolocation services from a table and every other URL with {} (the tags post's reply).
type exitTransport struct {
	mu       sync.Mutex
	geo      map[string]string // url -> body
	requests []*Request
	free     bool // answers through DoWithoutCookies as well (the optional capability)
	viaFree  int
}

func (x *exitTransport) answer(req *Request) (*Response, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.requests = append(x.requests, req)
	if body, ok := x.geo[req.URL]; ok {
		return &Response{Status: 200, Body: body}, nil
	}
	if strings.Contains(req.URL, "ipwho.is") || strings.Contains(req.URL, "geojs.io") || strings.Contains(req.URL, "ipinfo.io") {
		return &Response{Status: 503, Body: "down"}, nil
	}
	return &Response{Status: 200, Body: `{}`}, nil
}

func (x *exitTransport) Do(_ context.Context, req *Request) (*Response, error) { return x.answer(req) }
func (x *exitTransport) SetCookie(string, string, string)                      {}
func (x *exitTransport) Cookie(string, string) string                          { return "" }

func (x *exitTransport) lookups() (n int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, r := range x.requests {
		if strings.Contains(r.URL, "ipwho.is") || strings.Contains(r.URL, "geojs.io") || strings.Contains(r.URL, "ipinfo.io") {
			n++
		}
	}
	return
}

type cookieFreeTransport struct{ *exitTransport }

func (x cookieFreeTransport) DoWithoutCookies(_ context.Context, req *Request) (*Response, error) {
	x.exitTransport.mu.Lock()
	x.exitTransport.viaFree++
	x.exitTransport.mu.Unlock()
	return x.exitTransport.answer(req)
}

// service is the fake generator: it keeps the last tags request body.
func service(t *testing.T) (*datadome.Client, func() map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var last map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		last = nil
		_ = json.Unmarshal(b, &last)
		mu.Unlock()
		_, _ = io.WriteString(w, `{"payload":"jspl=x","session":"s1","userAgent":"UA"}`)
	}))
	t.Cleanup(ts.Close)
	c, err := datadome.New(datadome.Config{Endpoint: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	return c, func() map[string]any { mu.Lock(); defer mu.Unlock(); return last }
}

func tags() *datadome.TagsInput {
	return &datadome.TagsInput{Event: datadome.EventCH, Cookie: "c", SiteKey: "k", Referer: "https://www.seatgeek.com/"}
}

const ownWho = "https://ipwho.is/"

func whoBody(ip, zone string) string {
	return `{"ip":"` + ip + `","success":true,"timezone":{"id":"` + zone + `"}}`
}

func TestFlowSendsTheExitsZone(t *testing.T) {
	c, last := service(t)
	x := &exitTransport{geo: map[string]string{ownWho: whoBody("81.2.69.142", "Europe/London")}}
	s := c.Session(datadome.Session{})
	if _, err := SendTags(context.Background(), x, s, "https://www.seatgeek.com/js/", tags(), nil); err != nil {
		t.Fatal(err)
	}
	if w := last(); w["timezone"] != "Europe/London" || w["ip"] != "81.2.69.142" {
		t.Fatalf("wire timezone %v ip %v", w["timezone"], w["ip"])
	}
	// The lookup is a cookie-free JSON fetch, sent before the generator call.
	first := x.requests[0]
	if first.URL != ownWho || first.Method != "GET" {
		t.Fatalf("first request %s %s", first.Method, first.URL)
	}
	for _, h := range first.Headers {
		if h[0] == "cookie" {
			t.Errorf("the lookup carries the jar's cookie slot")
		}
	}
	// A second call through the same transport is free.
	if _, err := SendTags(context.Background(), x, s, "https://www.seatgeek.com/js/", tags(), nil); err != nil {
		t.Fatal(err)
	}
	if n := x.lookups(); n != 1 {
		t.Fatalf("%d lookups for two calls", n)
	}
}

func TestFlowUsesTheCookieFreeCapability(t *testing.T) {
	c, _ := service(t)
	x := &exitTransport{geo: map[string]string{ownWho: whoBody("81.2.69.142", "Europe/London")}}
	if _, err := SendTags(context.Background(), cookieFreeTransport{x}, c.Session(datadome.Session{}), "https://www.seatgeek.com/js/", tags(), nil); err != nil {
		t.Fatal(err)
	}
	if x.viaFree != 1 {
		t.Fatalf("lookup went through DoWithoutCookies %d times", x.viaFree)
	}
}

func TestFlowFollowsARotatedTransport(t *testing.T) {
	c, last := service(t)
	london := &exitTransport{geo: map[string]string{ownWho: whoBody("81.2.69.142", "Europe/London")}}
	paris := &exitTransport{geo: map[string]string{ownWho: whoBody("82.2.3.4", "Europe/Paris")}}
	dead := &exitTransport{} // every geolocation service is down through this exit
	s := c.Session(datadome.Session{})
	for i, st := range []struct {
		t    *exitTransport
		zone any
		ip   any
	}{
		{london, "Europe/London", "81.2.69.142"},
		{paris, "Europe/Paris", "82.2.3.4"},
		{dead, nil, nil}, // an exit that cannot be placed: no zone, never Paris's
		{london, "Europe/London", "81.2.69.142"},
	} {
		if _, err := SendTags(context.Background(), st.t, s, "https://www.seatgeek.com/js/", tags(), nil); err != nil {
			t.Fatal(err)
		}
		if w := last(); w["timezone"] != st.zone || w["ip"] != st.ip {
			t.Errorf("step %d: timezone %v ip %v, want %v %v", i, w["timezone"], w["ip"], st.zone, st.ip)
		}
	}
}

func TestFlowDoesNotLookUpWhenTheCallerNamedTheZoneOrOptedOut(t *testing.T) {
	c, last := service(t)
	x := &exitTransport{geo: map[string]string{ownWho: whoBody("81.2.69.142", "Europe/London")}}
	if _, err := SendTags(context.Background(), x, c.Session(datadome.Session{Timezone: "Asia/Tokyo"}), "https://www.seatgeek.com/js/", tags(), nil); err != nil {
		t.Fatal(err)
	}
	if w := last(); w["timezone"] != "Asia/Tokyo" || x.lookups() != 0 {
		t.Fatalf("explicit zone: %v, %d lookups", w["timezone"], x.lookups())
	}
	if _, err := SendTags(context.Background(), x, c.Session(datadome.Session{}), "https://www.seatgeek.com/js/", tags(), &SolveOptions{NoExitZone: true}); err != nil {
		t.Fatal(err)
	}
	if w := last(); w["timezone"] != nil || w["ip"] != nil || x.lookups() != 0 {
		t.Fatalf("opted out: %v %v, %d lookups", w["timezone"], w["ip"], x.lookups())
	}
	// Opted out, the caller's own address still goes along for the service to place.
	if _, err := SendTags(context.Background(), x, c.Session(datadome.Session{IP: "81.2.69.142"}), "https://www.seatgeek.com/js/", tags(), &SolveOptions{NoExitZone: true}); err != nil {
		t.Fatal(err)
	}
	if w := last(); w["timezone"] != nil || w["ip"] != "81.2.69.142" || x.lookups() != 0 {
		t.Fatalf("opted out with an ip: %v %v, %d lookups", w["timezone"], w["ip"], x.lookups())
	}
}

func TestFlowAsksAboutTheSessionIP(t *testing.T) {
	c, last := service(t)
	x := &exitTransport{geo: map[string]string{"https://ipwho.is/87.2.3.4": whoBody("87.2.3.4", "America/New_York")}}
	if _, err := SendTags(context.Background(), x, c.Session(datadome.Session{IP: "87.2.3.4"}), "https://www.seatgeek.com/js/", tags(), nil); err != nil {
		t.Fatal(err)
	}
	if w := last(); w["timezone"] != "America/New_York" || w["ip"] != "87.2.3.4" || x.requests[0].URL != "https://ipwho.is/87.2.3.4" {
		t.Fatalf("%v %v %s", w["timezone"], w["ip"], x.requests[0].URL)
	}
}

func TestEveryFlowCallResolvesTheExit(t *testing.T) {
	// The interstitial and slider flows resolve before they fetch the challenge page.
	c, _ := service(t)
	for name, run := range map[string]func(*exitTransport, *datadome.Session) error{
		"interstitial": func(x *exitTransport, s *datadome.Session) error {
			_, err := solveInterstitialAt(context.Background(), x, s, "https://www.seatgeek.com/", "https://geo.captcha-delivery.com/interstitial/?x=1", nil)
			return err
		},
		"slider": func(x *exitTransport, s *datadome.Session) error {
			_, err := solveSliderAt(context.Background(), x, s, "https://www.seatgeek.com/", "https://geo.captcha-delivery.com/captcha/?x=1", nil)
			return err
		},
	} {
		x := &exitTransport{geo: map[string]string{ownWho: whoBody("81.2.69.142", "Europe/London")}}
		_ = run(x, c.Session(datadome.Session{})) // the challenge page is not served: the call fails after the lookup
		if len(x.requests) < 2 || x.requests[0].URL != ownWho || strings.Contains(x.requests[1].URL, "ipwho") {
			t.Errorf("%s: requests %v", name, urls(x.requests))
		}
	}
}

func urls(rs []*Request) (out []string) {
	for _, r := range rs {
		out = append(out, r.URL)
	}
	return
}
