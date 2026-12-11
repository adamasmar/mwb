package clipboard

import (
	"context"
	"sync"
	"time"
)

type systemClipboard interface {
	changeCount() int64
	text() (string, bool)
	setText(string) int64
	setImage([]byte) (int64, error)
	files() []string
	setFile(string) (int64, error)
}

// Content is what the user copied: files take precedence over text, since
// copying a file in Finder also puts its name on the clipboard as text.
type Content struct {
	Text  string
	Files []string
}

// Local is the local clipboard. Changes it makes itself are not reported by
// Watch, so data received from a peer is not echoed back.
type Local struct {
	sys systemClipboard

	mu         sync.Mutex
	lastChange int64
}

// NewLocal opens the system clipboard.
func NewLocal() (*Local, error) {
	sys, err := newPasteboard()
	if err != nil {
		return nil, err
	}
	return &Local{sys: sys, lastChange: sys.changeCount()}, nil
}

// SetText replaces the clipboard contents with text.
func (l *Local) SetText(text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastChange = l.sys.setText(text)
}

// SetImage replaces the clipboard contents with an encoded image.
func (l *Local) SetImage(b []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, err := l.sys.setImage(b)
	if err == nil {
		l.lastChange = n
	}
	return err
}

// SetFile replaces the clipboard contents with a file, so it can be pasted
// in Finder.
func (l *Local) SetFile(path string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, err := l.sys.setFile(path)
	if err == nil {
		l.lastChange = n
	}
	return err
}

// Watch calls fn each time the user copies text or files, until ctx is done.
// Copies made before Watch starts are not reported.
func (l *Local) Watch(ctx context.Context, interval time.Duration, fn func(Content)) {
	l.mu.Lock()
	l.lastChange = l.sys.changeCount()
	l.mu.Unlock()

	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		l.mu.Lock()
		n := l.sys.changeCount()
		changed := n != l.lastChange
		l.lastChange = n
		l.mu.Unlock()
		if !changed {
			continue
		}
		if files := l.sys.files(); len(files) > 0 {
			fn(Content{Files: files})
		} else if text, ok := l.sys.text(); ok && text != "" {
			fn(Content{Text: text})
		}
	}
}
