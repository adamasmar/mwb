// Package clipboard implements MWB's inline clipboard format and the local
// clipboard access used to exchange it.
package clipboard

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

// MaxInlineSize is the largest compressed payload MWB sends over the message
// connection; larger data uses the separate clipboard port, which is not
// supported.
const MaxInlineSize = 1024 * 1024

const typeSep = "{4CFF57F7-BEDD-43d5-AE8F-27A61E886F2F}"

// EncodeText builds the payload MWB expects for copied text: a raw-deflated
// UTF-16LE string with a "TXT" section.
func EncodeText(text string) ([]byte, error) {
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(utf16le("TXT" + text + typeSep)); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecodeText extracts the plain text from an MWB text payload. Chunk padding
// after the deflate stream is ignored.
func DecodeText(data []byte) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(data)), 64*MaxInlineSize))
	if err != nil {
		return "", fmt.Errorf("inflate: %w", err)
	}
	u := make([]uint16, len(raw)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(raw[2*i:])
	}
	st := string(utf16.Decode(u))

	var fallback string
	for _, part := range strings.Split(st, typeSep) {
		if strings.Trim(part, "\x00") == "" {
			continue
		}
		switch {
		case strings.HasPrefix(strings.ToUpper(part), "TXT"):
			return part[3:], nil
		case strings.HasPrefix(strings.ToUpper(part), "RTF"), strings.HasPrefix(strings.ToUpper(part), "HTM"):
		default:
			if fallback == "" {
				fallback = part
			}
		}
	}
	if fallback == "" {
		return "", fmt.Errorf("no text in clipboard data")
	}
	return fallback, nil
}

func utf16le(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 2*len(u))
	for i, v := range u {
		binary.LittleEndian.PutUint16(b[2*i:], v)
	}
	return b
}
