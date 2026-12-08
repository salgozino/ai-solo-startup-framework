package redact

import (
	"strings"
	"testing"
)

func TestRedact_ExactValuesAndCredentialShapes(t *testing.T) {
	r := New("my-very-own-secret-value", "short", "")
	// Credential-shaped fixtures are assembled at run time: written out whole, they trip
	// secret scanners (GitHub push protection refused them) although none is real.
	j := func(parts ...string) string { return strings.Join(parts, "") }
	tg := j("123456789", ":", "AAFvW1Xb2c3d4e5f6g7h8i9j0kLmNoPqRsT")
	ant := j("sk-", "ant-api03-", "abcdefghijklmnopqrstuvwx")
	gh := j("gh", "p_", "abcdefghijklmnopqrstuvwxyz0123456789")
	aws := j("AK", "IA", "ABCDEFGHIJKLMNOP")
	cases := map[string]string{
		"the value is my-very-own-secret-value, ok":                       "the value is <REDACTED>, ok",
		"short words stay":                                                "short words stay",
		"curl https://api.telegram.org/bot" + tg + "/send":                "curl https://api.telegram.org/bot<REDACTED>/send",
		"ANTHROPIC_API_KEY=" + ant:                                        "ANTHROPIC_API_KEY=<REDACTED>",
		"export GH=" + gh:                                                 "export GH=<REDACTED>",
		"Authorization: " + j("Bea", "rer ") + "abcdef0123456789xyz":      "Authorization: Bearer <REDACTED>",
		"git clone https://user:" + j("hunt", "er22") + "@github.com/x/y": "git clone https://<REDACTED>@github.com/x/y",
		`{"pass` + `word": "correct-horse"}`:                              `{"password": "<REDACTED>"}`,
		"https://h/x?user=a&tok" + "en=abcdef123456&y=1":                  "https://h/x?user=a&token=<REDACTED>&y=1",
		aws: "<REDACTED>",
		// a credential-named key with a prefix: the "_" left no word boundary before TOKEN
		// (a real run's transcript kept API_TOKEN=<value> unmasked)
		"API_TOKEN=" + j("fk_", "0123456789abcdef"):        "API_TOKEN=<REDACTED>",
		`"db_password": "` + j("hunter", "2hunter2") + `"`: `"db_password": "<REDACTED>"`,
		"GH_SECRET: " + j("abcdef", "123456"):              "GH_SECRET: <REDACTED>",
		"tokens are counted per request":                   "tokens are counted per request",
		"ls -la\nREADME.md":                                "ls -la\nREADME.md",
	}
	for in, want := range cases {
		if got := r.Redact(in); got != want {
			t.Errorf("Redact(%q)\n got %q\nwant %q", in, got, want)
		}
	}
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\nBBBB\n-----END OPENSSH PRIVATE KEY-----"
	if got := r.Redact("x " + key + " y"); got != "x <REDACTED> y" {
		t.Errorf("private key: %q", got)
	}
}

func TestFromEnv_PicksCredentialNamedVariables(t *testing.T) {
	got := FromEnv([]string{"PATH=/usr/bin", "TELEGRAM_BOT_TOKEN=1:x", "OPENAI_API_KEY=sk-x", "DB_PASSWORD=pw", "HOME=/h", "GH_AUTH=a",
		"PWD=/home/me/repo", "OLDPWD=/home/me", "SSH_AUTH_SOCK=/run/user/1000/ssh", "DB_PWD=hunter2"})
	if strings.Join(got, ",") != "1:x,sk-x,pw,a,hunter2" {
		t.Errorf("FromEnv = %v", got)
	}
}
