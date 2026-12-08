package swarm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeLines(t *testing.T, path string, events ...Event) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, e := range events {
		b, _ := json.Marshal(e)
		f.Write(append(b, '\n'))
	}
}

func ev(seq int64, typ, task string, d Data) Event {
	return Event{Seq: seq, TS: time.Date(2026, 12, 7, 10, 0, int(seq), 0, time.UTC), Swarm: "s", Type: typ, Task: task, Data: d}
}

func TestProjection_MatchesTheKernelsOwnState(t *testing.T) {
	lim := Limits{Concurrency: 2, MaxTasks: 9, MaxUSD: 1}
	events := []Event{
		ev(1, EvSwarmStarted, "", Data{Goal: "g", Limits: &lim}),
		ev(2, EvTaskCreated, "t0", Data{Title: "Goal", Role: "coordinator", Kind: KindWork}),
		ev(3, EvTurnStarted, "t0", Data{Turn: 1}),
		ev(4, EvTaskCreated, "t1", Data{Title: "Code", Role: "engineer", Parent: "t0", Depth: 1, Outputs: []string{"a.go"}}),
		ev(5, EvTaskWaiting, "t0", Data{On: []string{"t1"}}),
		ev(6, EvTurnEnded, "t0", Data{Usage: nil}),
		ev(7, EvSwarmPaused, "", Data{Gate: GateBudget, Reason: "cost", Kind: LimitWall}),
		ev(8, EvTaskRework, "t1", Data{Objections: []string{"add tests"}}),
	}
	p := NewProjection()
	for _, e := range events {
		p.Apply(e)
	}
	got := p.Snapshot()
	st := newState()
	for _, e := range events {
		st.apply(e)
	}
	want := st.snapshot()
	if got.Seq != 8 || got.Goal != "g" || got.Gate != GateBudget || got.GateKind != LimitWall || len(got.Tasks) != 2 {
		t.Fatalf("snapshot = %+v", got)
	}
	if !got.StartedAt.Equal(events[0].TS) || !got.LastAt.Equal(events[7].TS) {
		t.Errorf("times: started %v last %v", got.StartedAt, got.LastAt)
	}
	if got.ActiveS != 3 { // t0's turn ran from seq 3 to seq 6
		t.Errorf("ActiveS = %v, want 3", got.ActiveS)
	}
	t1 := got.Tasks[1]
	if t1.Attempt != 1 || len(t1.Feedback) != 1 || t1.Feedback[0] != "add tests" {
		t.Errorf("t1 = %+v", t1)
	}
	if w := got.Tasks[0].WaitOn; len(w) != 1 || w[0] != "t1" {
		t.Errorf("t0 WaitOn = %v", w)
	}
	gb, _ := json.Marshal(got)
	wb, _ := json.Marshal(want)
	if string(gb) != string(wb) {
		t.Errorf("projection differs from the kernel state:\n got %s\nwant %s", gb, wb)
	}
}

func TestLogTailer_ReadsIncrementallyAndWaitsForATornLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	tl := NewLogTailer(path)
	if evs, err := tl.Next(); err != nil || len(evs) != 0 {
		t.Fatalf("missing file: %v, %v (want nothing, no error)", evs, err)
	}
	writeLines(t, path, ev(1, EvSwarmStarted, "", Data{Goal: "g"}), ev(2, EvTaskCreated, "t0", Data{Title: "Goal"}))
	evs, err := tl.Next()
	if err != nil || len(evs) != 2 || evs[1].Seq != 2 {
		t.Fatalf("first read: %v, %v", evs, err)
	}
	// a writer mid-line: the half line is not returned and not lost
	b, _ := json.Marshal(ev(3, EvTurnStarted, "t0", Data{Turn: 1}))
	f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	f.Write(b[:10])
	if evs, err := tl.Next(); err != nil || len(evs) != 0 {
		t.Fatalf("torn line: %v, %v", evs, err)
	}
	f.Write(append(b[10:], '\n'))
	f.Close()
	if evs, err := tl.Next(); err != nil || len(evs) != 1 || evs[0].Seq != 3 {
		t.Fatalf("completed line: %v, %v", evs, err)
	}
	// the file was never rewritten by the reader
	raw, _ := os.ReadFile(path)
	if n := len(raw); n == 0 || raw[n-1] != '\n' {
		t.Errorf("file changed: %q", raw)
	}
	// a malformed complete line is an error, as in FileLog.Read
	os.WriteFile(path, append(raw, []byte("{nope\n")...), 0o600)
	if _, err := tl.Next(); err == nil {
		t.Errorf("a malformed line must be reported")
	}
}

// A resume cuts off a torn last line (OpenFileLog) and appends after it: a tailer that
// saw the torn line must read the new lines whole.
func TestLogTailer_SurvivesAResumeCuttingATornLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	writeLines(t, path, ev(1, EvSwarmStarted, "", Data{Goal: "g"}))
	f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	f.Write([]byte(`{"seq":2,"type":"task.cre`))
	f.Close()
	tl := NewLogTailer(path)
	if evs, err := tl.Next(); err != nil || len(evs) != 1 {
		t.Fatalf("before resume: %v, %v", evs, err)
	}
	l, err := OpenFileLog(path) // the resume
	if err != nil {
		t.Fatal(err)
	}
	l.Append(ev(2, EvTaskCreated, "t0", Data{Title: "Goal"}))
	l.Close()
	evs, err := tl.Next()
	if err != nil || len(evs) != 1 || evs[0].Seq != 2 || evs[0].Data.Title != "Goal" {
		t.Fatalf("after resume: %+v, %v", evs, err)
	}
}
