package dashboard

import (
	"bytes"
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/transport/swarmapi"
)

//go:embed web
var webFS embed.FS

// CookieName holds the dashboard token once the browser opened the URL with ?token=.
const CookieName = "asf_dashboard"

// Server is the dashboard's HTTP surface.
type Server struct {
	Reg   *Registry
	Token string
	// AnyHost accepts any Host header. Off, only loopback hosts are accepted, which stops
	// DNS-rebinding pages from reaching the API through the browser.
	AnyHost bool
	// Poll is how often a stream re-reads the log (default 400ms).
	Poll time.Duration
	// Heartbeat is how often an idle stream sends a comment (default 15s).
	Heartbeat time.Duration
	// Control sends an operation to a live run (default: its control API).
	Control func(cf swarmapi.ControlFile, req swarmapi.Request) (swarmapi.Response, error)
}

// Handler returns the dashboard's handler.
func (s *Server) Handler() http.Handler {
	if s.Poll == 0 {
		s.Poll = 400 * time.Millisecond
	}
	if s.Heartbeat == 0 {
		s.Heartbeat = 15 * time.Second
	}
	if s.Control == nil {
		s.Control = func(cf swarmapi.ControlFile, req swarmapi.Request) (swarmapi.Response, error) {
			c := &swarmapi.Client{Base: "http://" + cf.Addr, Token: cf.Token}
			return c.Control(req)
		}
	}
	web, _ := fs.Sub(webFS, "web")
	files := http.FileServerFS(web)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/overview", s.overview)
	mux.HandleFunc("GET /api/runs/{key}", s.run)
	mux.HandleFunc("GET /api/runs/{key}/events", s.events)
	mux.HandleFunc("GET /api/runs/{key}/stream", s.stream)
	mux.HandleFunc("POST /api/runs/{key}/control", s.control)
	mux.HandleFunc("GET /api/runs/{key}/turns/{task}/{turn}", s.transcript)
	mux.Handle("GET /", files)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if !s.AnyHost && !loopbackHost(r.Host) {
			http.Error(w, "this dashboard answers on loopback hosts only", http.StatusMisdirectedRequest)
			return
		}
		// The URL printed at start carries the token once: trade it for a cookie and drop it
		// from the address bar (and from history and any Referer).
		if tok := r.URL.Query().Get("token"); tok != "" && r.Method == http.MethodGet {
			if !s.tokenOK(tok) {
				http.Error(w, "wrong dashboard token: open the URL printed by `company dashboard`", http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: CookieName, Value: s.Token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			q := r.URL.Query()
			q.Del("token")
			u := *r.URL
			u.RawQuery = q.Encode()
			http.Redirect(w, r, u.RequestURI(), http.StatusSeeOther)
			return
		}
		c, err := r.Cookie(CookieName)
		if err != nil || !s.tokenOK(c.Value) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not signed in: open the URL printed by `company dashboard`"})
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, unauthorizedPage) //nolint:errcheck
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request refused"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) tokenOK(got string) bool {
	return s.Token != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) == 1
}

// loopbackHost reports whether a Host header names this machine's loopback.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// sameOrigin guards state-changing requests: a JSON body (a cross-site form cannot send
// one without a CORS preflight, which is never answered) and, when the browser says where
// the request comes from, this very origin.
func sameOrigin(r *http.Request) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		if err != nil || u.Host != r.Host {
			return false
		}
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // the client went away
}

func (s *Server) overview(w http.ResponseWriter, _ *http.Request) {
	runs, inbox := s.Reg.Overview()
	if runs == nil {
		runs = []RunSummary{}
	}
	if inbox == nil {
		inbox = []InboxItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs, "inbox": inbox})
}

func (s *Server) run(w http.ResponseWriter, r *http.Request) {
	v, err := s.Reg.Run(r.PathValue("key"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if v.Inbox == nil {
		v.Inbox = []InboxItem{}
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	evs, err := s.Reg.Events(r.PathValue("key"), after)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if evs == nil {
		evs = evs[:0]
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": evs})
}

// stream is a Server-Sent Events feed of a run's new events. The browser re-fetches the
// run's snapshot when events arrive; the stream itself carries only the events.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if id := r.Header.Get("Last-Event-ID"); id != "" {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			after = n
		}
	}
	if _, err := s.Reg.Events(key, after); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 2000\n\n")
	fl.Flush()
	poll := time.NewTicker(s.Poll)
	defer poll.Stop()
	beat := time.NewTicker(s.Heartbeat)
	defer beat.Stop()
	for {
		evs, err := s.Reg.Events(key, after)
		if err != nil {
			return
		}
		for _, e := range evs {
			b, _ := json.Marshal(e)
			fmt.Fprintf(w, "id: %d\nevent: swarm\ndata: %s\n\n", e.Seq, b)
			after = e.Seq
		}
		if len(evs) > 0 {
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			fmt.Fprint(w, ": keepalive\n\n")
			fl.Flush()
		case <-poll.C:
		}
	}
}

func (s *Server) control(w http.ResponseWriter, r *http.Request) {
	var req swarmapi.Request
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, swarmapi.Response{Error: "bad request body: " + err.Error()})
		return
	}
	cf, err := s.Reg.Control(r.PathValue("key"))
	if err != nil {
		status := http.StatusConflict
		if errors.Is(err, ErrNoRun) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, swarmapi.Response{Error: err.Error()})
		return
	}
	resp, err := s.Control(cf, req)
	if err != nil {
		writeJSON(w, http.StatusConflict, swarmapi.Response{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

var taskIDRe = regexp.MustCompile(`^t[0-9]{1,6}$`)

// transcript serves <run>/turns/<task>-<turn>.jsonl, written (already redacted) by the
// swarm while the turn ran. The task id and turn are validated: no path ever comes from
// the request as is.
func (s *Server) transcript(w http.ResponseWriter, r *http.Request) {
	task, turnS := r.PathValue("task"), r.PathValue("turn")
	turn, err := strconv.Atoi(turnS)
	if !taskIDRe.MatchString(task) || err != nil || turn < 1 || turn > 10000 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad task or turn"})
		return
	}
	dir, err := s.Reg.Dir(r.PathValue("key"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, "turns", fmt.Sprintf("%s-%d.jsonl", task, turn)))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no transcript for this turn"})
		return
	}
	entries := []port.TranscriptEntry{}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var e port.TranscriptEntry
		if len(bytes.TrimSpace(line)) > 0 && json.Unmarshal(line, &e) == nil {
			entries = append(entries, e)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// Serve runs the handler on ln until ctx ends.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if srv.Shutdown(sctx) != nil {
			srv.Close() // open event streams never end on their own
		}
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

const unauthorizedPage = `<!doctype html><meta charset="utf-8"><title>Swarm dashboard</title>
<body style="font-family:system-ui;max-width:40rem;margin:4rem auto;padding:0 1rem">
<h1>Not signed in</h1>
<p>Open the URL that <code>company dashboard</code> printed when it started. It carries the token.</p>
<p lang="es">Abrí la URL que imprimió <code>company dashboard</code> al arrancar. Lleva el token.</p>
</body>`
