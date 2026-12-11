package network

import (
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/bketelsen/mwb/internal/protocol"
)

// runWaitingPeer behaves like a peer that reads the legacy preamble before
// sending its own, then acknowledges the listener's handshake.
func runWaitingPeer(conn net.Conn, securityKey string) error {
	magic := protocol.Get24BitHash(securityKey)
	dec, err := protocol.NewDecryptReader(conn, protocol.DeriveKey(securityKey), protocol.FixedIV())
	if err != nil {
		return err
	}
	if _, err := io.ReadFull(dec, make([]byte, 16)); err != nil {
		return err
	}
	enc, err := protocol.NewSchemeEncryptWriter(conn, securityKey, protocol.SchemeLegacy)
	if err != nil {
		return err
	}
	ranData := make([]byte, 16)
	_, _ = rand.Read(ranData)
	if _, err := enc.Write(ranData); err != nil {
		return err
	}
	hs := &protocol.Packet{Type: protocol.Handshake, ID: 1, Src: 7}
	hs.SetMachineName("WINHOST")
	buf := hs.Marshal()
	protocol.StampPacket(buf, magic)
	if _, err := enc.Write(buf); err != nil {
		return err
	}
	pktBuf := make([]byte, protocol.PacketSizeEx)
	if _, err := io.ReadFull(dec, pktBuf); err != nil {
		return err
	}
	if err := protocol.ValidatePacket(pktBuf, magic); err != nil {
		return err
	}
	protocol.ClearStamp(pktBuf)
	pkt, err := protocol.UnmarshalPacket(pktBuf)
	if err != nil {
		return err
	}
	if pkt.Type != protocol.Handshake {
		return fmt.Errorf("expected Handshake, got %d", pkt.Type)
	}
	ack := &protocol.Packet{Type: protocol.HandshakeAck, Src: 7, Des: pkt.Src}
	ack.Handshake.Machine1 = ^pkt.Handshake.Machine1
	ack.Handshake.Machine2 = ^pkt.Handshake.Machine2
	ack.Handshake.Machine3 = ^pkt.Handshake.Machine3
	ack.Handshake.Machine4 = ^pkt.Handshake.Machine4
	ack.SetMachineName("WINHOST")
	ackBuf := ack.Marshal()
	protocol.StampPacket(ackBuf, magic)
	_, err = enc.Write(ackBuf)
	return err
}

func TestListenAcceptsPeer(t *testing.T) {
	securityKey := "TestSecurityKey!!"
	old := sendFirstDelay
	sendFirstDelay = 200 * time.Millisecond
	t.Cleanup(func() { sendFirstDelay = old })

	cases := map[string]func(net.Conn) error{
		"peer speaks first": func(c net.Conn) error { return runFakeServer(c, securityKey, protocol.SchemeLegacy) },
		"peer waits":        func(c net.Conn) error { return runWaitingPeer(c, securityKey) },
	}
	for name, peer := range cases {
		t.Run(name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ln.Close() }()

			peerDone := make(chan error, 1)
			go func() {
				c, err := net.Dial("tcp", ln.Addr().String())
				if err != nil {
					peerDone <- err
					return
				}
				defer func() { _ = c.Close() }()
				peerDone <- peer(c)
				time.Sleep(500 * time.Millisecond)
			}()

			conn, err := Listen(ln, "127.0.0.1", securityKey, "mac")
			if err != nil {
				t.Fatalf("Listen: %v", err)
			}
			defer func() { _ = conn.Close() }()
			if err := <-peerDone; err != nil {
				t.Fatalf("peer: %v", err)
			}
		})
	}
}

func TestListenRejectsOtherHosts(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = Listen(ln, "192.0.2.1", "TestSecurityKey!!", "mac") }()

	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("read from rejected connection = %v, want EOF", err)
	}
	_ = ln.Close()
}
