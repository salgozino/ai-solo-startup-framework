package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/cookiejar"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/port/fake"
	"github.com/salgozino/ai-solo-startup-framework/dashboard"
)

func TestDashboardCmd_RefusesANonLoopbackAddressWithoutTheFlag(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runDashboardCmd(context.Background(), []string{"--addr", "0.0.0.0:0"}, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "--allow-remote") {
		t.Fatalf("err = %v", err)
	}
	if err := runDashboardCmd(context.Background(), []string{"--help"}, &out, &errOut); err != nil || !strings.Contains(errOut.String(), "usage: company dashboard") {
		t.Errorf("--help: %v %q", err, errOut.String())
	}
}

// The command prints a URL whose token signs the browser in, records itself so `swarm run`
// can link to its run, and stops (removing the record) when its context ends.
func TestDashboardCmd_ServesAndAnnouncesItself(t *testing.T) {
	cfgPath := swarmFixture(t, "")
	runs := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	out := &syncBuf{}
	done := make(chan error, 1)
	opened := make(chan string, 1)
	prev := openBrowser
	openBrowser = func(u string) error { opened <- u; return nil }
	t.Cleanup(func() { openBrowser = prev })
	go func() {
		done <- runDashboardCmd(ctx, []string{"--addr", "127.0.0.1:0", "--runs", runs, "--open"}, out, &bytes.Buffer{})
	}()

	re := regexp.MustCompile(`dashboard: (http://127\.0\.0\.1:\d+)/\?token=([0-9a-f]{48})`)
	eventually(t, "the dashboard URL", func() bool { return re.MatchString(out.String()) })
	m := re.FindStringSubmatch(out.String())
	base, token := m[1], m[2]
	if u := <-opened; u != base+"/?token="+token {
		t.Errorf("opened %q", u)
	}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	resp, err := c.Get(base + "/?token=" + token)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("sign in: %v %v", resp, err)
	}
	resp.Body.Close()
	if addr, ok := dashboard.Announced(); !ok || "http://"+addr != base {
		t.Errorf("announced %q %v, want %s", addr, ok, base)
	}

	// a swarm started now prints its dashboard link, and the dashboard lists it
	dir := filepath.Join(runs, "r1")
	swarmOut := &syncBuf{}
	sdone := make(chan error, 1)
	go func() {
		sdone <- startSwarm(context.Background(), runFile{Config: cfgPath, Swarm: "swarm-r1", Goal: "ship the app"}, dir, swarmOut,
			swarmOptions{providerFor: withPlay(teamPlay), gatewayOverride: &fake.Gateway{}})
	}()
	eventually(t, "the run link", func() bool { return strings.Contains(swarmOut.String(), "dashboard: "+base+"/#/runs/") })
	resp, err = c.Get(base + "/api/overview")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	buf.ReadFrom(resp.Body)
	resp.Body.Close()
	if !strings.Contains(buf.String(), `"name":"r1"`) {
		t.Errorf("overview lacks the run: %s", buf.String())
	}
	// steer it from the dashboard: reject, then approve, through the browser API
	key := regexp.MustCompile(`/#/runs/([0-9a-f]+)`).FindStringSubmatch(swarmOut.String())[1]
	eventually(t, "the plan gate", func() bool { return strings.Contains(swarmOut.String(), "PLAN of 2 tasks awaits you") })
	for _, body := range []string{`{"op":"approve_plan"}`} {
		req, _ := http.NewRequest(http.MethodPost, base+"/api/runs/"+key+"/control", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("control %s: %v %v", body, resp.Status, err)
		}
		resp.Body.Close()
	}
	eventually(t, "the approval request", func() bool { return strings.Contains(swarmOut.String(), "APPROVAL NEEDED") })
	req, _ := http.NewRequest(http.MethodPost, base+"/api/runs/"+key+"/control", strings.NewReader(`{"op":"verdict","task":"t0","approve":true}`))
	req.Header.Set("Content-Type", "application/json")
	if resp, err := c.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("verdict: %v %v", resp, err)
	}
	if err := <-sdone; err != nil {
		t.Fatalf("swarm: %v\n%s", err, swarmOut.String())
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("dashboard returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the dashboard did not stop")
	}
	if _, ok := dashboard.Announced(); ok {
		t.Errorf("the announcement outlived the dashboard")
	}
}
