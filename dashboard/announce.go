package dashboard

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/salgozino/ai-solo-startup-framework/transport/swarmapi"
)

// Announcement tells other commands (`company swarm run`) that a dashboard is running and
// where, so they can print a link to their run. It never holds the token: the browser that
// opened the dashboard already has its cookie.
type Announcement struct {
	Addr string `json:"addr"`
	PID  int    `json:"pid"`
}

func announcePath() (string, error) {
	dir, err := swarmapi.ControlDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(dir), "dashboard.json"), nil
}

// Announce records a running dashboard at addr; the returned function removes the record.
func Announce(addr string) (remove func(), err error) {
	path, err := announcePath()
	if err != nil {
		return func() {}, err
	}
	b, _ := json.Marshal(Announcement{Addr: addr, PID: os.Getpid()})
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		return func() {}, err
	}
	return func() {
		// only our own record: a second dashboard may have replaced it
		if a, err := readAnnouncement(path); err == nil && a.PID == os.Getpid() {
			os.Remove(path)
		}
	}, nil
}

// Announced returns the running dashboard's address, if any.
func Announced() (string, bool) {
	path, err := announcePath()
	if err != nil {
		return "", false
	}
	a, err := readAnnouncement(path)
	if err != nil || a.Addr == "" || !pidAlive(a.PID) {
		return "", false
	}
	return a.Addr, true
}

func readAnnouncement(path string) (Announcement, error) {
	var a Announcement
	b, err := os.ReadFile(path)
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return a, errors.New("malformed dashboard announcement")
	}
	return a, nil
}

// RunURL is the dashboard page of the run in runDir.
func RunURL(addr, runDir string) string {
	key, err := swarmapi.RunKey(runDir)
	if err != nil {
		return "http://" + addr + "/"
	}
	return "http://" + addr + "/#/runs/" + key
}
