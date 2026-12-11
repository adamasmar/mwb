// internal/network/client.go
package network

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	mrand "math/rand/v2"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bketelsen/mwb/internal/protocol"
)

// Conn represents an established, encrypted MWB connection.
type Conn struct {
	raw        net.Conn
	enc        *protocol.EncryptWriter
	dec        *protocol.DecryptReader
	magic      uint32
	Scheme     protocol.Scheme
	MachineID  uint32
	LocalName  string
	RemoteName string
	sendMu     sync.Mutex
}

// handshakeTimeout allows for the server to resolve the client's name before
// sending anything, which takes ~5s.
const handshakeTimeout = 10 * time.Second

// setupTimeout bounds the whole setup (preamble, IV exchange, handshake, and
// first heartbeat), for reads and writes. It is a var so tests can shorten it.
var setupTimeout = 2 * handshakeTimeout

// Connect establishes a TCP connection, performs IV exchange and handshake.
func Connect(addr, securityKey, machineName string, timeout time.Duration) (*Conn, error) {
	raw, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}

	ok := false
	defer func() {
		if !ok {
			_ = raw.Close()
		}
	}()

	if tc, ok := raw.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}

	c, err := setup(raw, securityKey, machineName, 0)
	if err != nil {
		return nil, err
	}
	ok = true
	return c, nil
}

func setup(raw net.Conn, securityKey, machineName string, sendFirstAfter time.Duration) (*Conn, error) {
	_ = raw.SetDeadline(time.Now().Add(setupTimeout))
	magic := protocol.Get24BitHash(securityKey)

	// The server sends its stream preamble and handshakes without waiting for
	// ours, so read the start of its stream to learn which encryption scheme
	// its PowerToys version uses, then answer with the same scheme.
	ranData := make([]byte, 16)
	if _, err := rand.Read(ranData); err != nil {
		return nil, fmt.Errorf("rand: %w", err)
	}

	probe := make([]byte, protocol.ProbeSize)
	var enc *protocol.EncryptWriter
	if sendFirstAfter > 0 {
		// An accepted peer may wait for us to speak first. If it stays silent,
		// open our stream with the legacy scheme, which every MWB version reads.
		_ = raw.SetReadDeadline(time.Now().Add(sendFirstAfter))
		n, err := io.ReadFull(raw, probe[:1])
		_ = raw.SetDeadline(time.Now().Add(setupTimeout))
		if n == 0 {
			var ne net.Error
			if !errors.As(err, &ne) || !ne.Timeout() {
				return nil, fmt.Errorf("read stream preamble: %w", err)
			}
			slog.Debug("peer silent, sending legacy preamble first")
			if enc, err = protocol.NewSchemeEncryptWriter(raw, securityKey, protocol.SchemeLegacy); err != nil {
				return nil, fmt.Errorf("encrypt stream: %w", err)
			}
			if _, err := enc.Write(ranData); err != nil {
				return nil, fmt.Errorf("send IV block: %w", err)
			}
			if _, err := io.ReadFull(raw, probe[:1]); err != nil {
				return nil, fmt.Errorf("read stream preamble: %w", err)
			}
		}
		if _, err := io.ReadFull(raw, probe[1:]); err != nil {
			return nil, fmt.Errorf("read stream preamble: %w", err)
		}
	} else if _, err := io.ReadFull(raw, probe); err != nil {
		return nil, fmt.Errorf("read stream preamble: %w", err)
	}

	scheme, peerKey, peerIV, offset, err := protocol.DetectScheme(probe, securityKey, magic)
	if err != nil {
		gKey, gMagic, gErr := protocol.DetectGarage(probe, securityKey)
		if gErr != nil {
			return nil, err
		}
		scheme, peerKey, peerIV, offset, magic = protocol.SchemeGarage, gKey, protocol.FixedIV(), 0, gMagic
	}
	slog.Debug("detected encryption scheme", "scheme", scheme)
	if enc != nil && scheme != protocol.SchemeLegacy {
		return nil, fmt.Errorf("peer answered our legacy preamble with scheme %v", scheme)
	}

	dec, err := protocol.NewDecryptReader(io.MultiReader(bytes.NewReader(probe[offset:]), raw), peerKey, peerIV)
	if err != nil {
		return nil, fmt.Errorf("decrypt stream: %w", err)
	}
	if enc == nil {
		if enc, err = protocol.NewSchemeEncryptWriter(raw, securityKey, scheme); err != nil {
			return nil, fmt.Errorf("encrypt stream: %w", err)
		}
		// IV exchange: send random 16-byte block, read peer's random block
		if _, err := enc.Write(ranData); err != nil {
			return nil, fmt.Errorf("send IV block: %w", err)
		}
	}
	peerRan := make([]byte, 16)
	if _, err := io.ReadFull(dec, peerRan); err != nil {
		return nil, fmt.Errorf("read IV block: %w", err)
	}

	// Generate a machine ID from random data
	machineID := uint32(ranData[0])<<24 | uint32(ranData[1])<<16 | uint32(ranData[2])<<8 | uint32(ranData[3])
	if machineID == 0 || machineID == 255 {
		machineID = 1
	}

	c := &Conn{
		raw:       raw,
		enc:       enc,
		dec:       dec,
		magic:     magic,
		Scheme:    scheme,
		MachineID: machineID,
		LocalName: machineName,
	}

	if err := c.doHandshake(machineName); err != nil {
		return nil, fmt.Errorf("handshake: %w", err)
	}

	// Send initial heartbeat to trigger device registration on the server
	hb := &protocol.Packet{
		Type: protocol.HeartbeatEx,
		Src:  c.MachineID,
		Des:  protocol.IDAll,
	}
	hb.SetMachineName(machineName)
	if err := c.SendPacket(hb); err != nil {
		return nil, fmt.Errorf("send heartbeat: %w", err)
	}

	_ = raw.SetDeadline(time.Time{})
	return c, nil
}

func (c *Conn) doHandshake(machineName string) error {
	hs := &protocol.Packet{
		Type: protocol.Handshake,
		ID:   1,
		Src:  c.MachineID,
		Des:  0,
	}

	// Random machine fields for challenge
	challenge := make([]byte, 16)
	_, _ = rand.Read(challenge)
	hs.Handshake.Machine1 = uint32(challenge[0])<<24 | uint32(challenge[1])<<16 | uint32(challenge[2])<<8 | uint32(challenge[3])
	hs.Handshake.Machine2 = uint32(challenge[4])<<24 | uint32(challenge[5])<<16 | uint32(challenge[6])<<8 | uint32(challenge[7])
	hs.Handshake.Machine3 = uint32(challenge[8])<<24 | uint32(challenge[9])<<16 | uint32(challenge[10])<<8 | uint32(challenge[11])
	hs.Handshake.Machine4 = uint32(challenge[12])<<24 | uint32(challenge[13])<<16 | uint32(challenge[14])<<8 | uint32(challenge[15])
	hs.SetMachineName(machineName)

	// Expected response: bitwise inverted fields
	expect1 := ^hs.Handshake.Machine1
	expect2 := ^hs.Handshake.Machine2
	expect3 := ^hs.Handshake.Machine3
	expect4 := ^hs.Handshake.Machine4

	// Send 10 handshake packets (per MWB protocol)
	for i := 0; i < 10; i++ {
		if err := c.SendPacket(hs); err != nil {
			return fmt.Errorf("send handshake %d: %w", i, err)
		}
	}

	// Read packets until we get a valid HandshakeAck
	for i := 0; i < 20; i++ {
		pkt, err := c.RecvPacket()
		if err != nil {
			return fmt.Errorf("recv: %w", err)
		}

		if pkt.Type == protocol.Handshake {
			// Peer's handshake; respond with ACK
			ack := &protocol.Packet{
				Type: protocol.HandshakeAck,
				Src:  c.MachineID,
				Des:  pkt.Src,
			}
			ack.Handshake.Machine1 = ^pkt.Handshake.Machine1
			ack.Handshake.Machine2 = ^pkt.Handshake.Machine2
			ack.Handshake.Machine3 = ^pkt.Handshake.Machine3
			ack.Handshake.Machine4 = ^pkt.Handshake.Machine4
			ack.SetMachineName(machineName)
			if err := c.SendPacket(ack); err != nil {
				return fmt.Errorf("send handshake ack: %w", err)
			}
			continue
		}

		if pkt.Type == protocol.HandshakeAck {
			if pkt.Handshake.Machine1 == expect1 &&
				pkt.Handshake.Machine2 == expect2 &&
				pkt.Handshake.Machine3 == expect3 &&
				pkt.Handshake.Machine4 == expect4 {
				c.RemoteName = pkt.MachineName()
				slog.Info("handshake complete", "remote", c.RemoteName)
				return nil
			}
			return fmt.Errorf("handshake verification failed")
		}
	}

	return fmt.Errorf("no HandshakeAck received")
}

// packetIDs numbers sent packets. The peer drops a packet whose ID is in its
// ring of recently processed IDs, which is zero-initialized and survives
// reconnects, so IDs keep increasing across connections from a random start
// rather than restarting at 1 and colliding with the previous connection's.
var packetIDs atomic.Int32

func init() {
	packetIDs.Store(1 + mrand.Int32N(1<<30))
}

func nextPacketID() int32 {
	for {
		id := packetIDs.Add(1)
		if id > 0 {
			return id
		}
		packetIDs.CompareAndSwap(id, 0)
	}
}

// SendPacket marshals, stamps, and sends a packet with the next packet ID.
func (c *Conn) SendPacket(p *protocol.Packet) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	p.ID = nextPacketID()
	buf := p.Marshal()
	protocol.StampPacket(buf, c.magic)
	_, err := c.enc.Write(buf)
	return err
}

// RecvPacket reads, validates, and unmarshals a packet.
func (c *Conn) RecvPacket() (*protocol.Packet, error) {
	buf := make([]byte, protocol.PacketSize)
	if _, err := io.ReadFull(c.dec, buf); err != nil {
		return nil, fmt.Errorf("read packet: %w", err)
	}

	if err := protocol.ValidatePacket(buf, c.magic); err != nil {
		return nil, err
	}
	protocol.ClearStamp(buf)

	pt := protocol.PackageType(buf[0])
	if protocol.IsBigPacket(pt) {
		ext := make([]byte, protocol.PacketSize)
		if _, err := io.ReadFull(c.dec, ext); err != nil {
			return nil, fmt.Errorf("read extended: %w", err)
		}
		full := make([]byte, protocol.PacketSizeEx)
		copy(full, buf)
		copy(full[protocol.PacketSize:], ext)
		return protocol.UnmarshalPacket(full)
	}

	return protocol.UnmarshalPacket(buf)
}

// sendFirstDelay is how long an accepted connection waits for the peer's
// preamble before sending its own.
var sendFirstDelay = 3 * time.Second

// Listen accepts one connection at a time on addr from allowedHost only, for
// peers such as a locked-down Windows PC that can connect out but refuses incoming connections.
// It returns the first connection that completes setup.
func Listen(ln net.Listener, allowedHost, securityKey, machineName string) (*Conn, error) {
	allowed, err := net.LookupHost(allowedHost)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", allowedHost, err)
	}
	for {
		raw, err := ln.Accept()
		if err != nil {
			return nil, fmt.Errorf("accept: %w", err)
		}
		remote, _, _ := net.SplitHostPort(raw.RemoteAddr().String())
		if !slices.Contains(allowed, remote) {
			slog.Warn("rejected connection from unexpected host", "remote", remote, "allowed", allowedHost)
			_ = raw.Close()
			continue
		}
		slog.Info("accepted connection", "remote", remote)
		if tc, ok := raw.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		c, err := setup(raw, securityKey, machineName, sendFirstDelay)
		if err != nil {
			_ = raw.Close()
			slog.Error("setup failed", "remote", remote, "err", err)
			continue
		}
		return c, nil
	}
}

// Close closes the connection.
func (c *Conn) Close() error {
	return c.raw.Close()
}
