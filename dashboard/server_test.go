package dashboard

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
	"github.com/salgozino/ai-solo-startup-framework/transport/swarmapi"
)

type sent struct {
	cf  swarmapi.ControlFile
	req swarmapi.Request
}

func testServer(t *testing.T) (*httptest.Server, *Server, map[string]string, *[]sent) {
	t.Helper()
	_, reg, keys := fixture(t)
	var calls []sent
	s := &Server{Reg: reg, Token: "dash-token", Poll: 10 * time.Millisecond, Heartbeat: time.Hour,
		Control: func(cf swarmapi.ControlFile, req swarmapi.Request) (swarmapi.Response, error) {
			calls = append(calls, sent{cf, req})
			if req.Op == "explode" {
				return swarmapi.Response{}, errors.New("no plan is awaiting approval")
			}
			return swarmapi.Response{OK: true}, nil
		}}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts, s, keys, &calls
}

// signedIn returns a client that opened the start URL and holds the cookie.
func signedIn(t *testing.T, ts *httptest.Server) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, err := c.Get(ts.URL + "/?token=dash-token")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Request.URL.RawQuery != "" {
		t.Fatalf("start URL: %d, landed on %s", resp.StatusCode, resp.Request.URL)
	}
	return c
}

func getJSON(t *testing.T, c *http.Client, url string, v any) int {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if v != nil {
		json.NewDecoder(resp.Body).Decode(v)
	}
	return resp.StatusCode
}

func post(t *testing.T, c *http.Client, ts *httptest.Server, path, body string, hdr map[string]string) (int, swarmapi.Response) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out swarmapi.Response
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestServer_TokenBecomesAnHttpOnlyCookieAndGuardsEverything(t *testing.T) {
	ts, _, _, _ := testServer(t)
	for _, path := range []string{"/", "/api/overview", "/app.js"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s without the cookie: %d", path, resp.StatusCode)
		}
	}
	if resp, _ := http.Get(ts.URL + "/?token=wrong"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", resp.StatusCode)
	}
	// the cookie: HttpOnly, SameSite=Strict
	nc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := nc.Get(ts.URL + "/?token=dash-token")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Errorf("start URL answer: %d -> %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	ck := resp.Cookies()
	if len(ck) != 1 || !ck[0].HttpOnly || ck[0].SameSite != http.SameSiteStrictMode || ck[0].Name != CookieName {
		t.Errorf("cookie = %+v", ck)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("CSP = %q", csp)
	}
	if rp := resp.Header.Get("Referrer-Policy"); rp != "no-referrer" {
		t.Errorf("Referrer-Policy = %q", rp)
	}

	c := signedIn(t, ts)
	var ov struct {
		Runs  []RunSummary `json:"runs"`
		Inbox []InboxItem  `json:"inbox"`
	}
	if code := getJSON(t, c, ts.URL+"/api/overview", &ov); code != 200 || len(ov.Runs) != 4 || len(ov.Inbox) != 3 {
		t.Errorf("overview: %d %+v", code, ov)
	}
}

func TestServer_RefusesNonLoopbackHosts(t *testing.T) {
	ts, s, _, _ := testServer(t)
	c := signedIn(t, ts)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	req.Host = "evil.example:80"
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("rebinding host: %d", resp.StatusCode)
	}
	for _, h := range []string{"127.0.0.1:7777", "localhost:7777", "[::1]:7777", "localhost"} {
		if !loopbackHost(h) {
			t.Errorf("%s must count as loopback", h)
		}
	}
	s.AnyHost = true
	ts2 := httptest.NewServer(s.Handler())
	defer ts2.Close()
	req, _ = http.NewRequest(http.MethodGet, ts2.URL+"/?token=dash-token", nil)
	req.Host = "box.lan:7777"
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode == http.StatusMisdirectedRequest {
		t.Errorf("AnyHost: %v %v", resp.StatusCode, err)
	}
}

func TestServer_ControlGoesToTheLiveRunOnly(t *testing.T) {
	ts, _, keys, calls := testServer(t)
	c := signedIn(t, ts)
	code, resp := post(t, c, ts, "/api/runs/"+keys["live"]+"/control", `{"op":"reject_plan","text":"smaller"}`, nil)
	if code != 200 || !resp.OK || len(*calls) != 1 {
		t.Fatalf("control: %d %+v calls %d", code, resp, len(*calls))
	}
	if got := (*calls)[0]; got.cf.Token != "tok" || got.req.Op != swarmapi.OpRejectPlan || got.req.Text != "smaller" {
		t.Errorf("forwarded %+v", got)
	}
	// the kernel's refusal comes back as a 409 with its message
	if code, resp := post(t, c, ts, "/api/runs/"+keys["live"]+"/control", `{"op":"explode"}`, nil); code != http.StatusConflict || resp.Error != "no plan is awaiting approval" {
		t.Errorf("refusal: %d %+v", code, resp)
	}
	if code, resp := post(t, c, ts, "/api/runs/"+keys["stale"]+"/control", `{"op":"pause"}`, nil); code != http.StatusConflict || !strings.Contains(resp.Error, "not live") {
		t.Errorf("stale run: %d %+v", code, resp)
	}
	if code, _ := post(t, c, ts, "/api/runs/ffff/control", `{"op":"pause"}`, nil); code != http.StatusNotFound {
		t.Errorf("unknown run: %d", code)
	}
	if code, _ := post(t, c, ts, "/api/runs/"+keys["live"]+"/control", `{"op":"pause","sneaky":1}`, nil); code != http.StatusBadRequest {
		t.Errorf("unknown field: %d", code)
	}
	// cross-site attempts never reach the run
	n := len(*calls)
	for name, hdr := range map[string]map[string]string{
		"other origin":     {"Origin": "http://evil.example"},
		"cross-site fetch": {"Sec-Fetch-Site": "cross-site"},
		"form body":        {"Content-Type": "text/plain"},
	} {
		if code, _ := post(t, c, ts, "/api/runs/"+keys["live"]+"/control", `{"op":"pause"}`, hdr); code != http.StatusForbidden {
			t.Errorf("%s: %d", name, code)
		}
	}
	if len(*calls) != n {
		t.Errorf("a cross-site request reached the run")
	}
}

func TestServer_StreamSendsNewEventsAsTheyAreLogged(t *testing.T) {
	ts, _, keys, _ := testServer(t)
	c := signedIn(t, ts)
	var v View
	getJSON(t, c, ts.URL+"/api/runs/"+keys["live"], &v)
	if v.Summary.State != StatePaused || len(v.Snapshot.Tasks) != 3 || len(v.Inbox) != 2 {
		t.Fatalf("run view: %+v", v.Summary)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/runs/"+keys["live"]+"/stream?after="+itoa(v.Summary.Seq), nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	l, _ := swarm.OpenFileLog(filepath.Join(v.Summary.Dir, "events.jsonl"))
	l.Append(swarm.Event{Seq: v.Summary.Seq + 1, TS: t0.Add(time.Hour), Type: swarm.EvNoteInjected, Task: "t1", Data: swarm.Data{From: "operator", To: "t1", Body: "hi"}})
	l.Close()
	br := bufio.NewReader(resp.Body)
	var id, data string
	for id == "" || data == "" {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("stream ended: %v", err)
		}
		switch {
		case strings.HasPrefix(line, "id: "):
			id = strings.TrimSpace(line[4:])
		case strings.HasPrefix(line, "data: "):
			data = line[6:]
		}
	}
	var got swarm.Event
	json.Unmarshal([]byte(data), &got)
	if id != itoa(v.Summary.Seq+1) || got.Type != swarm.EvNoteInjected || got.Data.Body != "hi" {
		t.Errorf("streamed id %s event %+v", id, got)
	}
}

func TestServer_ServesTheEmbeddedApp(t *testing.T) {
	ts, _, _, _ := testServer(t)
	c := signedIn(t, ts)
	resp, err := c.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "<!doctype html>") {
		t.Errorf("index: %d %q", resp.StatusCode, b)
	}
	_ = os.Getpid
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestServer_ServesATurnTranscriptAndValidatesThePath(t *testing.T) {
	ts, _, keys, _ := testServer(t)
	c := signedIn(t, ts)
	var v View
	getJSON(t, c, ts.URL+"/api/runs/"+keys["live"], &v)
	os.MkdirAll(filepath.Join(v.Summary.Dir, "turns"), 0o700)
	os.WriteFile(filepath.Join(v.Summary.Dir, "turns", "t0-1.jsonl"),
		[]byte(`{"kind":"tool_call","tool":"bash","input":"{\"command\":\"ls\"}"}`+"\n"+`{"kind":"text","text":"done"}`+"\n"), 0o600)
	var tr struct {
		Entries []struct{ Kind, Tool, Input, Text string } `json:"entries"`
	}
	if code := getJSON(t, c, ts.URL+"/api/runs/"+keys["live"]+"/turns/t0/1", &tr); code != 200 || len(tr.Entries) != 2 || tr.Entries[0].Tool != "bash" || tr.Entries[1].Text != "done" {
		t.Errorf("transcript: %d %+v", code, tr)
	}
	if code := getJSON(t, c, ts.URL+"/api/runs/"+keys["live"]+"/turns/t0/2", nil); code != 404 {
		t.Errorf("missing turn: %d", code)
	}
	for _, bad := range []string{"/turns/..%2f..%2fx/1", "/turns/t0/0", "/turns/t0/x", "/turns/events/1"} {
		if code := getJSON(t, c, ts.URL+"/api/runs/"+keys["live"]+bad, nil); code != 400 && code != 404 {
			t.Errorf("%s: %d", bad, code)
		}
	}
}
