package network

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/bketelsen/mwb/internal/clipboard"
	"github.com/bketelsen/mwb/internal/protocol"
)

const (
	// MaxFileSize is the largest file MWB transfers through the clipboard.
	MaxFileSize = 100 << 20

	fileHeaderSize = 1024

	// bigClipboardTimeout is how long after a copy MWB still transfers the
	// data when the user switches machines.
	bigClipboardTimeout = 30 * time.Second

	fileHandshakeTimeout = 30 * time.Second
	fileTransferTimeout  = 10 * time.Minute
)

// The peer sometimes ignores a ClipboardAsk, so it is repeated while nothing
// has connected back, at most once per askRetryMin.
var askRetryMin = 3 * time.Second

// FileSink receives data the peer sends over the clipboard socket.
type FileSink interface {
	SetText(text string)
	SetImage(data []byte) error
	SetFile(path string) error
}

// Files transfers copied files (and clipboard data too large to send inline)
// over MWB's clipboard port. The peer always connects in: to push data the
// Mac asked for with ClipboardAsk, or to pull a file the Mac offered.
type Files struct {
	Key string
	Dir string // where received files are saved
	// Sink is told about received data; nil only saves files.
	Sink FileSink
	// OnReceived is called with the path of each saved file.
	OnReceived func(path string)
	// OnSent is called with the path of each file the peer pulled.
	OnSent func(path string)

	mu       sync.Mutex
	conn     *Conn
	offer    string
	peerID   uint32
	peerBeat time.Time
	asked    time.Time // last ClipboardAsk for the current peerBeat
	incoming time.Time // last clipboard connection from the peer

	// askRetries are the delays after a ClipboardAsk at which it is repeated
	// if the peer has not connected back yet.
	askRetries []time.Duration
}

// Attach makes c the connection files are transferred for.
func (f *Files) Attach(c *Conn) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.conn, f.peerBeat, f.asked = c, time.Time{}, time.Time{}
}

// Detach forgets c if it is still the current connection.
func (f *Files) Detach(c *Conn) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn == c {
		f.conn = nil
	}
}

// Offer makes path available for the peer to paste, and tells the peer a
// file was copied so it fetches it when the user switches back to it.
func (f *Files) Offer(path string) error {
	f.mu.Lock()
	f.offer = path
	c := f.conn
	f.mu.Unlock()
	if c == nil {
		return nil
	}
	pkt := &protocol.Packet{Type: protocol.Clipboard, Src: c.MachineID, Des: protocol.IDAll}
	pkt.SetMachineName(c.LocalName)
	return c.SendPacket(pkt)
}

// ClearOffer withdraws the offered file, after the user copies something else.
func (f *Files) ClearOffer() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.offer = ""
}

// PeerCopied records that the peer copied a file or large data.
func (f *Files) PeerCopied(src uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.peerID, f.peerBeat, f.asked = src, time.Now(), time.Time{}
}

// Activated is called when the peer starts sending input to this machine. If
// the peer copied something shortly before, it asks the peer to push it.
func (f *Files) Activated() {
	if f.ask() {
		f.mu.Lock()
		retries := f.askRetries
		if retries == nil {
			retries = []time.Duration{askRetryMin, 8 * time.Second}
		}
		f.mu.Unlock()
		for _, d := range retries {
			time.AfterFunc(d, func() { f.ask() })
		}
	}
}

// ask sends a ClipboardAsk if the peer copied something recently and has not
// connected back since the last ask. It reports whether this was a first ask.
func (f *Files) ask() bool {
	f.mu.Lock()
	if f.peerBeat.IsZero() || time.Since(f.peerBeat) >= bigClipboardTimeout {
		f.peerBeat = time.Time{}
		f.mu.Unlock()
		return false
	}
	first := f.asked.IsZero()
	if !first && (f.incoming.After(f.asked) || time.Since(f.asked) < askRetryMin) {
		f.mu.Unlock()
		return false
	}
	c, id := f.conn, f.peerID
	if c == nil {
		f.mu.Unlock()
		return false
	}
	f.asked = time.Now()
	f.mu.Unlock()
	pkt := &protocol.Packet{Type: protocol.ClipboardAsk, Src: c.MachineID, Des: id}
	pkt.SetMachineName(c.LocalName)
	if err := c.SendPacket(pkt); err != nil {
		slog.Warn("could not ask peer for copied data", "err", err)
		return first
	}
	if first {
		slog.Info("asked peer for copied data")
	} else {
		slog.Info("asked peer again for copied data")
	}
	return first
}

// Serve accepts clipboard connections on ln from allowedHost only.
func (f *Files) Serve(ln net.Listener, allowedHost string) error {
	allowed, err := net.LookupHost(allowedHost)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", allowedHost, err)
	}
	for {
		raw, err := ln.Accept()
		if err != nil {
			return fmt.Errorf("accept: %w", err)
		}
		remote, _, _ := net.SplitHostPort(raw.RemoteAddr().String())
		if !slices.Contains(allowed, remote) {
			slog.Warn("rejected clipboard connection from unexpected host", "remote", remote)
			_ = raw.Close()
			continue
		}
		go func() {
			defer func() { _ = raw.Close() }()
			if err := f.handle(raw); err != nil {
				slog.Warn("clipboard transfer failed", "err", err)
			}
		}()
	}
}

func (f *Files) handle(raw net.Conn) error {
	f.mu.Lock()
	c := f.conn
	f.mu.Unlock()
	if c == nil {
		return errors.New("not connected")
	}
	f.mu.Lock()
	f.incoming = time.Now()
	f.mu.Unlock()
	_ = raw.SetDeadline(time.Now().Add(fileHandshakeTimeout))
	push, enc, dec, err := shakeHand(raw, f.Key, c)
	if err != nil {
		return fmt.Errorf("handshake: %w", err)
	}
	_ = raw.SetDeadline(time.Now().Add(fileTransferTimeout))
	if push {
		return f.receive(dec)
	}
	f.mu.Lock()
	path := f.offer
	f.mu.Unlock()
	if path == "" {
		slog.Info("peer asked for a file but none is copied")
		return nil
	}
	sent, err := sendFile(enc, path)
	if sent && f.OnSent != nil {
		f.OnSent(path)
	}
	return err
}

// shakeHand runs MWB's clipboard socket handshake. Each side sends a random
// block and a header package naming itself; the accepting side always offers
// to receive, and the connecting side's package type says which way data
// flows. It reports whether the peer is pushing data to us.
func shakeHand(rw io.ReadWriter, key string, c *Conn) (push bool, enc *protocol.EncryptWriter, dec *protocol.DecryptReader, err error) {
	if enc, err = protocol.NewSchemeEncryptWriter(rw, key, c.Scheme); err != nil {
		return false, nil, nil, err
	}
	ran := make([]byte, 16)
	_, _ = rand.Read(ran)
	if _, err = enc.Write(ran); err != nil {
		return false, nil, nil, err
	}
	pkt := &protocol.Packet{Type: protocol.ClipboardPush, Src: c.MachineID}
	pkt.SetMachineName(c.LocalName)
	if _, err = enc.Write(pkt.Marshal()); err != nil {
		return false, nil, nil, err
	}

	if dec, err = protocol.NewSchemeDecryptReader(rw, key, c.Scheme); err != nil {
		return false, nil, nil, err
	}
	if _, err = io.ReadFull(dec, ran); err != nil {
		return false, nil, nil, fmt.Errorf("read random block: %w", err)
	}
	buf := make([]byte, protocol.PacketSizeEx)
	if _, err = io.ReadFull(dec, buf); err != nil {
		return false, nil, nil, fmt.Errorf("read header package: %w", err)
	}
	switch t := protocol.PackageType(buf[0]); t {
	case protocol.ClipboardPush:
		return true, enc, dec, nil
	case protocol.Clipboard:
		return false, enc, dec, nil
	default:
		return false, nil, nil, fmt.Errorf("unexpected package type %d", t)
	}
}

func (f *Files) receive(r io.Reader) error {
	h := make([]byte, fileHeaderSize)
	if _, err := io.ReadFull(r, h); err != nil {
		return fmt.Errorf("read file header: %w", err)
	}
	size, name, err := parseFileHeader(h)
	if err != nil {
		return err
	}
	if size == 0 {
		slog.Warn("peer could not send its copied data", "reason", baseName(name))
		return nil
	}
	if size > MaxFileSize {
		return fmt.Errorf("peer data too large: %d bytes", size)
	}
	data := io.LimitReader(r, size)

	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, "text") || strings.HasPrefix(lower, "image") {
		b, err := io.ReadAll(data)
		if err != nil {
			return fmt.Errorf("read data: %w", err)
		}
		if int64(len(b)) != size {
			return fmt.Errorf("received %d of %d bytes", len(b), size)
		}
		if f.Sink == nil {
			return nil
		}
		if strings.HasPrefix(lower, "image") {
			if err := f.Sink.SetImage(b); err != nil {
				return err
			}
			slog.Info("clipboard image received", "bytes", size)
			return nil
		}
		text, err := clipboard.DecodeText(b)
		if err != nil {
			return err
		}
		f.Sink.SetText(text)
		slog.Info("clipboard text received", "chars", len([]rune(text)))
		return nil
	}

	path, err := saveFile(f.Dir, baseName(name), data, size)
	if err != nil {
		return err
	}
	slog.Info("file received", "path", path, "bytes", size)
	if f.Sink != nil {
		if err := f.Sink.SetFile(path); err != nil {
			slog.Warn("could not put received file on clipboard", "err", err)
		}
	}
	if f.OnReceived != nil {
		f.OnReceived(path)
	}
	return nil
}

// saveFile writes exactly size bytes from r to a new file named name in dir,
// adding a number to the name if a file with that name already exists.
func saveFile(dir, name string, r io.Reader, size int64) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".mwb-incoming-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	n, err := io.Copy(tmp, r)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("receive file: %w", err)
	}
	if n != size {
		return "", fmt.Errorf("received %d of %d bytes", n, size)
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		path := filepath.Join(dir, name)
		if i > 1 {
			path = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		}
		// Link fails if path exists, so an existing file is never replaced.
		if err := os.Link(tmp.Name(), path); err == nil {
			return path, nil
		} else if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
}

// sendFile sends the file at path as MWB's SendClipboardData does: a header
// with its size and path, then its contents padded to a whole package.
// sendFile sends path to the peer, or a header saying why it can't. It
// reports whether the file's contents were sent.
func sendFile(w io.Writer, path string) (bool, error) {
	fi, err := os.Stat(path)
	var file *os.File
	var header string
	switch {
	case err != nil:
		header = "0*" + path + " not found!"
	case fi.IsDir():
		header = "0*" + path + " - Folder is not supported, zip it first!"
	case fi.Size() > MaxFileSize:
		header = "0*" + path + " - File too big (greater than 100MB), please drag and drop the file instead!"
	default:
		if file, err = os.Open(path); err != nil {
			header = "0*" + path + " not found!"
			break
		}
		defer func() { _ = file.Close() }()
		header = fmt.Sprintf("%d*%s", fi.Size(), headerPath(path))
	}
	if _, err := w.Write(encodeFileHeader(header)); err != nil {
		return false, err
	}
	if file == nil {
		slog.Warn("could not send copied file", "reason", header[2:])
		return false, nil
	}
	n, err := writePadded(w, file)
	if err != nil {
		return false, err
	}
	slog.Info("file sent", "path", path, "bytes", n)
	return true, nil
}

// headerPath returns the path to put in a file header. The receiver keeps
// only the file name, but treats names starting with "text" or "image" as
// clipboard data, so the leading "/" of the path must be kept.
func headerPath(path string) string {
	const maxChars = fileHeaderSize/2 - 24
	if len(utf16.Encode([]rune(path))) <= maxChars {
		return path
	}
	return "/" + filepath.Base(path)
}

// writePadded copies r to w, then pads it with zeros to a multiple of the
// package size, as MWB does.
func writePadded(w io.Writer, r io.Reader) (int64, error) {
	buf := make([]byte, 1<<20)
	var total int64
	for {
		n, err := io.ReadFull(r, buf)
		total += int64(n)
		if err == nil {
			if _, err := w.Write(buf); err != nil {
				return total, err
			}
			continue
		}
		if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return total, err
		}
		padded := n + protocol.PacketSize - n%protocol.PacketSize
		clear(buf[n:padded])
		_, err = w.Write(buf[:padded])
		return total, err
	}
}

func encodeFileHeader(s string) []byte {
	b := make([]byte, fileHeaderSize)
	u := utf16.Encode([]rune(s))
	for i := 0; i < len(u) && 2*i+1 < len(b); i++ {
		binary.LittleEndian.PutUint16(b[2*i:], u[i])
	}
	return b
}

// parseFileHeader decodes a "<size>*<name>" header.
func parseFileHeader(b []byte) (int64, string, error) {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		if c := binary.LittleEndian.Uint16(b[i:]); c != 0 {
			u = append(u, c)
		}
	}
	s := string(utf16.Decode(u))
	sizeStr, name, ok := strings.Cut(s, "*")
	size, err := strconv.ParseInt(sizeStr, 10, 64)
	if !ok || err != nil || size < 0 {
		return 0, "", fmt.Errorf("bad file header")
	}
	if i := strings.IndexByte(name, '*'); i >= 0 {
		name = name[:i]
	}
	return size, name, nil
}

// baseName returns a safe local file name for a Windows or Unix path.
func baseName(path string) string {
	if i := strings.LastIndexAny(path, `\/`); i >= 0 {
		path = path[i+1:]
	}
	path = strings.Map(func(r rune) rune {
		if r < 0x20 || r == ':' {
			return -1
		}
		return r
	}, path)
	path = strings.TrimSpace(path)
	if path == "" || strings.Trim(path, ".") == "" {
		return "file"
	}
	return path
}
