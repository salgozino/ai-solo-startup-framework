package swarm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// Projection folds a swarm's events into the same read-only Snapshot the kernel serves,
// with the same rules (State.apply). It is how a reader outside the kernel process — the
// dashboard — sees a swarm, live or finished, from its log alone.
type Projection struct{ st *State }

// NewProjection returns an empty projection.
func NewProjection() *Projection { return &Projection{st: newState()} }

// Apply folds one event. Events must arrive in log order.
func (p *Projection) Apply(e Event) { p.st.apply(e) }

// Snapshot returns the swarm as of the last applied event. Running counts the tasks whose
// status is running (the kernel's own count of turns in flight is not in the log).
func (p *Projection) Snapshot() Snapshot { return p.st.snapshot() }

// LogTailer reads a JSONL event log incrementally, read-only. Unlike OpenFileLog it never
// opens the file for writing and never repairs it: the log may belong to a live swarm in
// another process. A last line still being written is held back until it is complete.
type LogTailer struct {
	path string
	off  int64 // end of the last complete line handled
	line int
}

// NewLogTailer returns a tailer of the log at path. The file need not exist yet.
func NewLogTailer(path string) *LogTailer { return &LogTailer{path: path} }

// Next returns the events appended since the previous call. A missing file yields nothing.
// Reading restarts at the end of the last complete line every time, so a torn line that a
// resume cuts off (OpenFileLog) is never half-consumed. A malformed complete line is an
// error (replaying past it would show a different swarm); the tailer stays before it.
func (t *LogTailer) Next() ([]Event, error) {
	f, err := os.Open(t.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() < t.off {
		return nil, fmt.Errorf("swarm: log %s shrank below what was already read", t.path)
	}
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return nil, err
	}
	buf, err := io.ReadAll(io.LimitReader(f, 64<<20))
	if err != nil {
		return nil, err
	}
	var out []Event
	for {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return out, nil
		}
		if line := bytes.TrimSpace(buf[:i]); len(line) > 0 {
			var e Event
			if err := json.Unmarshal(line, &e); err != nil {
				return out, fmt.Errorf("swarm: log %s: malformed line %d", t.path, t.line+1)
			}
			out = append(out, e)
		}
		t.line++
		t.off += int64(i + 1)
		buf = buf[i+1:]
	}
}

// AppendEvent appends one event to the log at path of a swarm that is not running (the
// kernel is the only writer while it runs), numbered after the last one.
func AppendEvent(path, swarmID, typ string, d Data) error {
	evs, err := NewLogTailer(path).Next()
	if err != nil {
		return err
	}
	var seq int64
	if n := len(evs); n > 0 {
		seq = evs[n-1].Seq
	}
	l, err := OpenFileLog(path)
	if err != nil {
		return err
	}
	defer l.Close()
	return l.Append(Event{Seq: seq + 1, TS: time.Now().UTC(), Swarm: swarmID, Type: typ, Data: d})
}
