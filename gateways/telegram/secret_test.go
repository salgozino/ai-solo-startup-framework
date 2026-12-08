package telegram

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
)

// Found by a real run: a network failure returned Go's *url.Error, whose text is the full
// request URL — and Telegram puts the bot token in the URL path. The error then went to
// the terminal and into the event log. No error from Send may ever contain the token.
func TestSend_ErrorsNeverContainTheBotToken(t *testing.T) {
	const token = "123456789:AAsecretsecretsecretsecretsecret42"
	t.Setenv("TG_SECRET_TEST_TOKEN", token)
	t.Setenv("TG_SECRET_TEST_OWNER", "42")

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close() // connection refused
	reset := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close() // the peer drops the connection mid-request, as Telegram did
	}))
	defer reset.Close()
	garbage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<html>bad gateway</html>"))
	}))
	defer garbage.Close()

	for name, base := range map[string]string{"refused": closed.URL, "dropped": reset.URL, "not json": garbage.URL, "bad url": "http://[::1"} {
		gw, err := NewWithBase("TG_SECRET_TEST_TOKEN", "TG_SECRET_TEST_OWNER", base)
		if err != nil {
			t.Fatal(err)
		}
		err = gw.Send(context.Background(), port.OutboundMessage{Channel: "telegram", Body: "hi"})
		if err == nil {
			t.Errorf("%s: Send succeeded against a broken endpoint", name)
			continue
		}
		if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "AAsecret") {
			t.Errorf("%s: the error contains the bot token: %v", name, err)
		}
		if !strings.HasPrefix(err.Error(), "telegram: ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
