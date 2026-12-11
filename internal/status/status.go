// Package status publishes mwb's connection state to a small JSON file that
// a menu bar app can show. It never holds the security key or clipboard data.
package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// State is what mwb is doing.
type State string

const (
	Waiting   State = "waiting"
	Connected State = "connected"
	Stopped   State = "stopped"
)

// File describes the last file transferred.
type File struct {
	Direction string    `json:"direction"` // "received" or "sent"
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	At        time.Time `json:"at"`
}

// Status is the content of the status file.
type Status struct {
	PID      int       `json:"pid"`
	State    State     `json:"state"`
	Peer     string    `json:"peer,omitempty"`
	Since    time.Time `json:"since"`
	LastFile *File     `json:"last_file,omitempty"`
}

// Writer keeps the status file at Path up to date. A nil Writer does nothing.
type Writer struct {
	Path string

	mu sync.Mutex
	s  Status
}

// DefaultPath is where the menu bar app looks for the status file.
func DefaultPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "mwb", "status.json")
}

// SetState records a new connection state; peer is empty unless connected.
func (w *Writer) SetState(state State, peer string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.s.PID, w.s.State, w.s.Peer, w.s.Since = os.Getpid(), state, peer, time.Now()
	w.write()
}

// FileTransferred records a file sent to or received from the peer.
func (w *Writer) FileTransferred(direction, path string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.s.LastFile = &File{Direction: direction, Name: filepath.Base(path), Path: path, At: time.Now()}
	w.write()
}

func (w *Writer) write() {
	data, err := json.Marshal(w.s)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(w.Path), 0o700); err != nil {
		return
	}
	tmp := w.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, w.Path)
}
