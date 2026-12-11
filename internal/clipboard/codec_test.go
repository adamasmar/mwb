package clipboard

import (
	"bytes"
	"compress/flate"
	"testing"
)

func TestTextRoundTrip(t *testing.T) {
	for _, text := range []string{"hello", "GUID 4cff57f7 ✓ 😀\r\nline2", string(bytes.Repeat([]byte("x"), 5000))} {
		data, err := EncodeText(text)
		if err != nil {
			t.Fatal(err)
		}
		// Chunks are zero-padded to 48 bytes on the wire.
		data = append(data, make([]byte, 48-len(data)%48)...)
		got, err := DecodeText(data)
		if err != nil {
			t.Fatal(err)
		}
		if got != text {
			t.Fatalf("got %q, want %q", got, text)
		}
	}
}

func TestDecodePrefersTXTSection(t *testing.T) {
	var buf bytes.Buffer
	w, _ := flate.NewWriter(&buf, flate.DefaultCompression)
	_, _ = w.Write(utf16le("RTF{\\rtf1 bold}" + typeSep + "HTM<b>bold</b>" + typeSep + "TXTbold" + typeSep))
	_ = w.Close()
	got, err := DecodeText(buf.Bytes())
	if err != nil || got != "bold" {
		t.Fatalf("got %q, %v", got, err)
	}
}
