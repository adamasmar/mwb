package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWriterPublishesStateAndLastFile(t *testing.T) {
	w := &Writer{Path: filepath.Join(t.TempDir(), "state", "status.json")}
	w.SetState(Connected, "WINHOST")
	w.FileTransferred("received", "/tmp/x/report.csv")

	data, err := os.ReadFile(w.Path)
	if err != nil {
		t.Fatal(err)
	}
	var s Status
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	if s.State != Connected || s.Peer != "WINHOST" || s.PID != os.Getpid() {
		t.Fatalf("status %+v", s)
	}
	if s.LastFile == nil || s.LastFile.Name != "report.csv" || s.LastFile.Direction != "received" {
		t.Fatalf("last file %+v", s.LastFile)
	}
	if info, _ := os.Stat(w.Path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", info.Mode().Perm())
	}

	w.SetState(Waiting, "")
	data, _ = os.ReadFile(w.Path)
	s = Status{}
	_ = json.Unmarshal(data, &s)
	if s.State != Waiting || s.Peer != "" || s.LastFile == nil {
		t.Fatalf("after disconnect %+v", s)
	}
}
