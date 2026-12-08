package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeEnv(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// unset makes sure a variable is absent for the test and restored after it.
func unset(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		t.Setenv(n, "x") // registers the restore
		os.Unsetenv(n)
	}
}

func TestLoadDotEnv_ParsesTheCommonForms(t *testing.T) {
	unset(t, "DE_PLAIN", "DE_EXPORTED", "DE_SINGLE", "DE_DOUBLE", "DE_COMMENTED", "DE_EMPTY", "DE_EQUALS")
	path := writeEnv(t, `# a comment

DE_PLAIN=123:ABC-def_ghi
export DE_EXPORTED = spaced
DE_SINGLE='literal $HOME # not a comment'
DE_DOUBLE="two\nlines \"quoted\""
DE_COMMENTED=value # trailing comment
DE_EMPTY=
DE_EQUALS=a=b=c
`)
	set, err := LoadDotEnv(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(set, ","); got != "DE_PLAIN,DE_EXPORTED,DE_SINGLE,DE_DOUBLE,DE_COMMENTED,DE_EMPTY,DE_EQUALS" {
		t.Errorf("set = %s", got)
	}
	for name, want := range map[string]string{
		"DE_PLAIN": "123:ABC-def_ghi", "DE_EXPORTED": "spaced", "DE_SINGLE": "literal $HOME # not a comment",
		"DE_DOUBLE": "two\nlines \"quoted\"", "DE_COMMENTED": "value", "DE_EMPTY": "", "DE_EQUALS": "a=b=c",
	} {
		if got := os.Getenv(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestLoadDotEnv_TheRealEnvironmentWins(t *testing.T) {
	unset(t, "DE_NEW")
	t.Setenv("DE_ALREADY", "from the shell")
	set, err := LoadDotEnv(writeEnv(t, "DE_ALREADY=from the file\nDE_NEW=from the file\n"))
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("DE_ALREADY") != "from the shell" || os.Getenv("DE_NEW") != "from the file" {
		t.Errorf("DE_ALREADY=%q DE_NEW=%q", os.Getenv("DE_ALREADY"), os.Getenv("DE_NEW"))
	}
	if len(set) != 1 || set[0] != "DE_NEW" {
		t.Errorf("set = %v, want only DE_NEW", set)
	}
}

func TestLoadDotEnv_MissingFileIsFineAndBadLinesNeverLeakTheirContent(t *testing.T) {
	if set, err := LoadDotEnv(filepath.Join(t.TempDir(), ".env")); err != nil || set != nil {
		t.Errorf("missing file: %v, %v", set, err)
	}
	for name, body := range map[string]string{
		"no assignment":      "s3cr3t-token-value\n",
		"bad name":           "1BAD=s3cr3t-token-value\n",
		"unterminated quote": "DE_Q=\"s3cr3t-token-value\n",
	} {
		_, err := LoadDotEnv(writeEnv(t, "DE_OK=1\n"+body))
		if err == nil || !strings.Contains(err.Error(), "line 2") {
			t.Errorf("%s: err = %v, want an error naming line 2", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "s3cr3t") {
			t.Errorf("%s: the error quotes the line: %v", name, err)
		}
	}
	os.Unsetenv("DE_OK")
}
