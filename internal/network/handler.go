// internal/network/handler.go
package network

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/bketelsen/mwb/internal/clipboard"

	"github.com/bketelsen/mwb/internal/input"
	"github.com/bketelsen/mwb/internal/protocol"
)

// MouseDevice is the interface for mouse injection.
type MouseDevice interface {
	MoveTo(x, y int32) error
	ButtonDown(button uint16) error
	ButtonUp(button uint16) error
	Wheel(delta int32) error
}

// KeyboardDevice is the interface for keyboard injection.
type KeyboardDevice interface {
	KeyDown(code uint16) error
	KeyUp(code uint16) error
}

// ClipboardSink receives clipboard data sent by the peer.
type ClipboardSink interface {
	SetText(text string)
	SetImage(data []byte) error
}

// Handler processes incoming MWB packets and injects input events.
type Handler struct {
	Mouse     MouseDevice
	Keyboard  KeyboardDevice
	Clipboard ClipboardSink // nil disables clipboard sharing
	Files     *Files        // nil disables file transfer

	clip      []byte
	clipImage bool

	heldKeys    map[uint16]bool
	heldButtons map[uint16]bool
	lastInput   time.Time
}

// inputGap is how long input must stop before the next input is treated as
// the cursor coming back to this machine. The peer stops sending input when
// the cursor leaves, so a key or button released after that is never
// released here.
const inputGap = 3 * time.Second

// HandlePacket dispatches a packet to the appropriate handler.
func (h *Handler) HandlePacket(pkt *protocol.Packet) {
	switch pkt.Type {
	case protocol.Mouse:
		h.activated()
		h.inputArrived()
		h.handleMouse(pkt)
	case protocol.Keyboard:
		h.activated()
		h.inputArrived()
		h.handleKeyboard(pkt)
	case protocol.MachineSwitched:
		h.activated()
	case protocol.ClipboardText, protocol.ClipboardImage:
		if h.clip == nil {
			h.clipImage = pkt.Type == protocol.ClipboardImage
		}
		if len(h.clip) < clipboard.MaxInlineSize+protocol.ClipboardChunkSize {
			h.clip = append(h.clip, pkt.Data[:]...)
		}
	case protocol.ClipboardDataEnd:
		h.handleClipboard()
	case protocol.Clipboard:
		if h.Files == nil {
			slog.Info("peer copied a file or large data; file transfer is off")
			return
		}
		slog.Info("peer copied a file or large data")
		h.Files.PeerCopied(pkt.Src)
	case protocol.Hello, protocol.Awake, protocol.HandshakeAck:
		// expected control packets — ignore silently
	default:
		slog.Debug("unhandled packet type", "type", pkt.Type)
	}
}

func (h *Handler) inputArrived() {
	now := time.Now()
	if !h.lastInput.IsZero() && now.Sub(h.lastInput) > inputGap {
		h.ReleaseHeld()
	}
	h.lastInput = now
}

// ReleaseHeld releases keys and mouse buttons that are still held, for
// example because the peer switched away before the user let go of them.
func (h *Handler) ReleaseHeld() {
	for code := range h.heldKeys {
		if err := h.Keyboard.KeyUp(code); err != nil {
			slog.Error("keyboard input error", "err", err)
		}
		slog.Info("released key left held", "code", code)
	}
	for b := range h.heldButtons {
		if err := h.Mouse.ButtonUp(b); err != nil {
			slog.Error("mouse input error", "err", err)
		}
		slog.Info("released mouse button left held", "button", b)
	}
	clear(h.heldKeys)
	clear(h.heldButtons)
}

func (h *Handler) keyDown(code uint16) error {
	if err := h.Keyboard.KeyDown(code); err != nil {
		return err
	}
	if h.heldKeys == nil {
		h.heldKeys = map[uint16]bool{}
	}
	h.heldKeys[code] = true
	return nil
}

func (h *Handler) keyUp(code uint16) error {
	delete(h.heldKeys, code)
	return h.Keyboard.KeyUp(code)
}

func (h *Handler) buttonDown(b uint16) error {
	if err := h.Mouse.ButtonDown(b); err != nil {
		return err
	}
	if h.heldButtons == nil {
		h.heldButtons = map[uint16]bool{}
	}
	h.heldButtons[b] = true
	return nil
}

func (h *Handler) buttonUp(b uint16) error {
	delete(h.heldButtons, b)
	return h.Mouse.ButtonUp(b)
}

// activated is called when input for this machine arrives, which means the
// user switched to it.
func (h *Handler) activated() {
	if h.Files != nil {
		h.Files.Activated()
	}
}

func (h *Handler) handleClipboard() {
	data, image := h.clip, h.clipImage
	h.clip, h.clipImage = nil, false
	if h.Clipboard == nil || len(data) == 0 {
		return
	}
	if image {
		if err := h.Clipboard.SetImage(data); err != nil {
			slog.Warn("could not set clipboard image", "err", err)
			return
		}
		slog.Info("clipboard image received", "bytes", len(data))
		return
	}
	text, err := clipboard.DecodeText(data)
	if err != nil {
		slog.Warn("could not decode clipboard text", "err", err)
		return
	}
	h.Clipboard.SetText(text)
	slog.Info("clipboard text received", "chars", len([]rune(text)))
}

// SendClipboardText sends text to the peer's clipboard.
func SendClipboardText(c *Conn, text string) error {
	data, err := clipboard.EncodeText(text)
	if err != nil {
		return err
	}
	if len(data) > clipboard.MaxInlineSize {
		return fmt.Errorf("clipboard text too large to share (%d bytes compressed)", len(data))
	}
	for _, pkt := range clipboardPackets(c.MachineID, data) {
		if err := c.SendPacket(pkt); err != nil {
			return err
		}
	}
	return nil
}

// clipboardPackets splits an encoded text payload into ClipboardText chunks
// followed by ClipboardDataEnd, as MWB sends them.
func clipboardPackets(src uint32, data []byte) []*protocol.Packet {
	var pkts []*protocol.Packet
	for i := 0; i < len(data); i += protocol.ClipboardChunkSize {
		pkt := &protocol.Packet{Type: protocol.ClipboardText, Src: src, Des: protocol.IDAll}
		copy(pkt.Data[:], data[i:])
		pkts = append(pkts, pkt)
	}
	return append(pkts, &protocol.Packet{Type: protocol.ClipboardDataEnd, Src: src, Des: protocol.IDAll})
}

func (h *Handler) handleMouse(pkt *protocol.Packet) {
	md := pkt.Mouse
	slog.Debug("mouse", "x", md.X, "y", md.Y, "flags", md.DwFlags)
	// Windows reports the cursor up to one pixel past the screen edge
	// (e.g. X=-34 at the left edge of a 1920px screen). Clamp to the device
	// range so the pointer lands exactly on the edge, where hot corners are.
	md.X = clampAbs(md.X)
	md.Y = clampAbs(md.Y)
	var err error
	switch int(md.DwFlags) {
	case protocol.WM_MOUSEMOVE:
		err = h.Mouse.MoveTo(md.X, md.Y)
	case protocol.WM_LBUTTONDOWN:
		if err = h.Mouse.MoveTo(md.X, md.Y); err == nil {
			err = h.buttonDown(input.BTN_LEFT)
		}
	case protocol.WM_LBUTTONUP:
		if err = h.Mouse.MoveTo(md.X, md.Y); err == nil {
			err = h.buttonUp(input.BTN_LEFT)
		}
	case protocol.WM_RBUTTONDOWN:
		if err = h.Mouse.MoveTo(md.X, md.Y); err == nil {
			err = h.buttonDown(input.BTN_RIGHT)
		}
	case protocol.WM_RBUTTONUP:
		if err = h.Mouse.MoveTo(md.X, md.Y); err == nil {
			err = h.buttonUp(input.BTN_RIGHT)
		}
	case protocol.WM_MBUTTONDOWN:
		if err = h.Mouse.MoveTo(md.X, md.Y); err == nil {
			err = h.buttonDown(input.BTN_MIDDLE)
		}
	case protocol.WM_MBUTTONUP:
		if err = h.Mouse.MoveTo(md.X, md.Y); err == nil {
			err = h.buttonUp(input.BTN_MIDDLE)
		}
	case protocol.WM_MOUSEWHEEL:
		delta := md.WheelDelta / 120
		if delta == 0 && md.WheelDelta > 0 {
			delta = 1
		} else if delta == 0 && md.WheelDelta < 0 {
			delta = -1
		}
		err = h.Mouse.Wheel(delta)
	default:
		slog.Debug("unhandled mouse event", "flags", md.DwFlags)
		return
	}
	if err != nil {
		slog.Error("mouse input error", "err", err)
	}
}

func (h *Handler) handleKeyboard(pkt *protocol.Packet) {
	kd := pkt.Keyboard
	keyCode, ok := input.VKToKeyCode(kd.WVk)
	if !ok {
		slog.Debug("unknown VK code", "vk", kd.WVk)
		return
	}
	var err error
	isUp := (kd.DwFlags & protocol.LLKHF_UP) != 0
	if isUp {
		err = h.keyUp(keyCode)
	} else {
		err = h.keyDown(keyCode)
	}
	if err != nil {
		slog.Error("keyboard input error", "err", err)
	}
}

// clampAbs limits an absolute coordinate to the 0-65535 device range.
func clampAbs(v int32) int32 {
	return min(max(v, 0), 65535)
}
