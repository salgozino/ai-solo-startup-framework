package config

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// LoadDotEnv reads KEY=VALUE lines from the file at path into the process environment and
// returns the names it set. A variable that is already set is never overwritten: the real
// environment always wins over the file. A missing file is not an error.
//
// The format is the common dotenv subset: blank lines and lines starting with # are
// skipped, an optional "export " prefix is accepted, values may be wrapped in single
// quotes (taken literally) or double quotes (\n, \t, \\ and \" are unescaped), and an
// unquoted value ends at a " #" comment. There is no variable interpolation.
//
// Errors name the file and the line but never quote the line: it may hold a secret.
func LoadDotEnv(path string) (set []string, err error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("config: %s: %w", path, err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || !envVarName.MatchString(key) {
			return set, fmt.Errorf("config: %s: line %d is not NAME=value", path, n)
		}
		value, err := dotEnvValue(strings.TrimSpace(value))
		if err != nil {
			return set, fmt.Errorf("config: %s: line %d (%s): %w", path, n, key, err)
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, value); err != nil {
			return set, fmt.Errorf("config: %s: line %d (%s): %w", path, n, key, err)
		}
		set = append(set, key)
	}
	return set, sc.Err()
}

func dotEnvValue(v string) (string, error) {
	switch {
	case len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'':
		return v[1 : len(v)-1], nil
	case len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"':
		return strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\"`, `"`, `\\`, `\`).Replace(v[1 : len(v)-1]), nil
	case strings.HasPrefix(v, `"`) || strings.HasPrefix(v, `'`):
		return "", fmt.Errorf("unterminated quote")
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v, nil
}
