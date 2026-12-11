package network

import (
	"bytes"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bketelsen/mwb/internal/protocol"
)

const testFileKey = `Test\Key1234567`

type fakeFileSink struct{ files chan string }

func (f *fakeFileSink) SetText(string)            {}
func (f *fakeFileSink) SetImage([]byte) error     { return nil }
func (f *fakeFileSink) SetFile(path string) error { f.files <- path; return nil }

// testConn returns a Garage Conn whose sent packets are written to out.
func testConn(t *testing.T, out io.Writer) *Conn {
	t.Helper()
	enc, err := protocol.NewEncryptWriter(out, protocol.DeriveGarageKey(testFileKey), protocol.FixedIV())
	if err != nil {
		t.Fatal(err)
	}
	return &Conn{enc: enc, Scheme: protocol.SchemeGarage, MachineID: 7, LocalName: "mac"}
}

// sentPackets decrypts the packets written by testConn.
func sentPackets(t *testing.T, b []byte) []*protocol.Packet {
	t.Helper()
	dec, _ := protocol.NewDecryptReader(bytes.NewReader(b), protocol.DeriveGarageKey(testFileKey), protocol.FixedIV())
	var pkts []*protocol.Packet
	for {
		buf := make([]byte, protocol.PacketSizeEx)
		if _, err := io.ReadFull(dec, buf[:protocol.PacketSize]); err != nil {
			return pkts
		}
		if protocol.IsBigPacket(protocol.PackageType(buf[0])) {
			if _, err := io.ReadFull(dec, buf[protocol.PacketSize:]); err != nil {
				t.Fatal(err)
			}
		} else {
			buf = buf[:protocol.PacketSize]
		}
		protocol.ClearStamp(buf)
		p, _ := protocol.UnmarshalPacket(buf)
		pkts = append(pkts, p)
	}
}

func TestFilesAsksPeerAfterCopyAndSwitch(t *testing.T) {
	var out bytes.Buffer
	f := &Files{askRetries: []time.Duration{}}
	f.Attach(testConn(t, &out))
	f.Activated() // no copy yet
	f.PeerCopied(3)
	f.Activated()
	f.Activated() // only asks once per copy
	pkts := sentPackets(t, out.Bytes())
	if len(pkts) != 1 || pkts[0].Type != protocol.ClipboardAsk || pkts[0].Des != 3 || pkts[0].MachineName() != "mac" {
		t.Fatalf("sent %+v", pkts)
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) asks(t *testing.T) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(sentPackets(t, b.buf.Bytes()))
}

func TestFilesRepeatsAskUntilPeerConnects(t *testing.T) {
	old := askRetryMin
	askRetryMin = 10 * time.Millisecond
	t.Cleanup(func() { askRetryMin = old })

	out := &lockedBuffer{}
	f := &Files{askRetries: []time.Duration{30 * time.Millisecond}}
	f.Attach(testConn(t, out))
	f.PeerCopied(3)
	f.Activated()
	time.Sleep(80 * time.Millisecond)
	if n := out.asks(t); n != 2 {
		t.Fatalf("sent %d asks, want a retry when the peer never connects", n)
	}

	f.PeerCopied(3)
	f.Activated()
	f.mu.Lock()
	f.incoming = time.Now()
	f.mu.Unlock()
	time.Sleep(80 * time.Millisecond)
	if n := out.asks(t); n != 3 {
		t.Fatalf("sent %d asks, want no retry once the peer connected", n)
	}
}

// startFiles runs a Files server on loopback for a Garage peer.
func startFiles(t *testing.T) (*Files, string, *fakeFileSink) {
	t.Helper()
	sink := &fakeFileSink{files: make(chan string, 4)}
	f := &Files{Key: testFileKey, Dir: t.TempDir(), Sink: sink}
	f.Attach(testConn(t, io.Discard))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() { _ = f.Serve(ln, "127.0.0.1") }()
	return f, ln.Addr().String(), sink
}

// dialAsWindows connects like MWB's ShakeHand with the given package type.
func dialAsWindows(t *testing.T, addr string, typ protocol.PackageType) (net.Conn, *protocol.EncryptWriter, *protocol.DecryptReader) {
	t.Helper()
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	enc, err := protocol.NewSchemeEncryptWriter(raw, testFileKey, protocol.SchemeGarage)
	if err != nil {
		t.Fatal(err)
	}
	ran := make([]byte, 16)
	_, _ = rand.Read(ran)
	pkt := &protocol.Packet{Type: typ, Src: 3}
	pkt.SetMachineName("WINHOST")
	if _, err := enc.Write(append(ran, pkt.Marshal()...)); err != nil {
		t.Fatal(err)
	}
	dec, err := protocol.NewSchemeDecryptReader(raw, testFileKey, protocol.SchemeGarage)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16+protocol.PacketSizeEx)
	if _, err := io.ReadFull(dec, buf); err != nil {
		t.Fatal(err)
	}
	got, _ := protocol.UnmarshalPacket(buf[16:])
	if got.Type != protocol.ClipboardPush || got.Src != 7 || got.MachineName() != "mac" {
		t.Fatalf("handshake package = %+v, name %q", got, got.MachineName())
	}
	return raw, enc, dec
}

func TestFilesReceivesPushedFile(t *testing.T) {
	f, addr, sink := startFiles(t)
	content := []byte("hello from windows")

	for _, want := range []string{"notes.txt", "notes (2).txt"} {
		_, enc, _ := dialAsWindows(t, addr, protocol.ClipboardPush)
		var b bytes.Buffer
		b.Write(encodeFileHeader(`18*C:\Users\me\notes.txt`))
		if _, err := writePadded(&b, bytes.NewReader(content)); err != nil {
			t.Fatal(err)
		}
		if _, err := enc.Write(b.Bytes()); err != nil {
			t.Fatal(err)
		}
		select {
		case path := <-sink.files:
			if path != filepath.Join(f.Dir, want) {
				t.Fatalf("saved to %s, want %s", path, want)
			}
			got, _ := os.ReadFile(path)
			if !bytes.Equal(got, content) {
				t.Fatalf("content = %q", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("file not received")
		}
	}
	entries, _ := os.ReadDir(f.Dir)
	if len(entries) != 2 {
		t.Fatalf("dir has %d entries, want 2 (temp files left behind?)", len(entries))
	}
}

func TestFilesSendsOfferedFile(t *testing.T) {
	f, addr, _ := startFiles(t)
	path := filepath.Join(t.TempDir(), "report.pdf")
	content := bytes.Repeat([]byte("x"), 70)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.Offer(path); err != nil {
		t.Fatal(err)
	}

	raw, _, dec := dialAsWindows(t, addr, protocol.Clipboard)
	h := make([]byte, fileHeaderSize)
	if _, err := io.ReadFull(dec, h); err != nil {
		t.Fatal(err)
	}
	size, name, err := parseFileHeader(h)
	if err != nil || size != 70 || name != path {
		t.Fatalf("header = %d %q %v", size, name, err)
	}
	// 70 bytes padded to whole 32-byte packages, then the Mac closes.
	rest := make([]byte, 96)
	if _, err := io.ReadFull(dec, rest); err != nil || !bytes.Equal(rest[:70], content) {
		t.Fatalf("read file: %v", err)
	}
	if n, _ := raw.Read(make([]byte, 1)); n != 0 {
		t.Fatal("extra data after padding")
	}
}

func TestFilesRefusesFolder(t *testing.T) {
	var b bytes.Buffer
	if sent, err := sendFile(&b, t.TempDir()); err != nil || sent {
		t.Fatal(err)
	}
	size, name, err := parseFileHeader(b.Bytes())
	if err != nil || size != 0 || !strings.Contains(name, "Folder is not supported") || b.Len() != fileHeaderSize {
		t.Fatalf("header = %d %q %v, len %d", size, name, err, b.Len())
	}
}

func TestBaseName(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Users\me\a.txt`: "a.txt",
		"/tmp/b.png":        "b.png",
		`C:\x\..`:           "file",
		"":                  "file",
		"c:d\x01.txt":       "cd.txt",
	} {
		if got := baseName(in); got != want {
			t.Errorf("baseName(%q) = %q, want %q", in, got, want)
		}
	}
}
