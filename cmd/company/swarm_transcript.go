package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/redact"
)

// transcriptLimit caps each field of a recorded step; a tool can return megabytes.
const transcriptLimit = 16 << 10

// TranscriptPath is where the steps of one turn are recorded: <run>/turns/<task>-<turn>.jsonl.
// The task and turn numbers of turn.started are the reference to it; the event log itself
// stays small. A turn rerun after a crash keeps its number and overwrites the file.
func transcriptPath(runDir, task string, turn int) string {
	return filepath.Join(runDir, "turns", fmt.Sprintf("%s-%d.jsonl", task, turn))
}

// recordTranscript returns ctx with an observer that appends the turn's steps, redacted
// and truncated, to its transcript file, and the function that closes the file.
func recordTranscript(ctx context.Context, path string, r *redact.Redactor) (context.Context, func()) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return ctx, func() {}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return ctx, func() {}
	}
	var mu sync.Mutex
	ctx = port.WithTranscriptObserver(ctx, func(e port.TranscriptEntry) {
		for _, s := range []*string{&e.Text, &e.Input, &e.Output} {
			*s = r.Redact(*s)
			if len(*s) > transcriptLimit {
				*s, e.Truncated = (*s)[:transcriptLimit], true
			}
		}
		if e.TS.IsZero() {
			e.TS = time.Now()
		}
		mu.Lock()
		defer mu.Unlock()
		enc := json.NewEncoder(f)
		enc.SetEscapeHTML(false)
		enc.Encode(e) //nolint:errcheck // best effort: a transcript never fails a turn
	})
	return ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		f.Close()
	}
}
