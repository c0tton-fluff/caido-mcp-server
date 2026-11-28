package tools

import (
	"encoding/base64"
	"fmt"
	"unicode/utf8"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/httputil"
)

// wsMaxFrameBodyLimit caps per-frame body reads on WebSocket replay entries
// (matching caido_list_ws_messages), so up to 100 frames cannot return
// unbounded payloads.
const wsMaxFrameBodyLimit = 65536

// WebSocket frame payloads arrive as base64 Blobs (the GraphQL serialization
// of a byte string). These helpers turn one into the same {body, bodyEncoding,
// bodySize, truncated} envelope the HTTP tools use, so a binary frame is not
// mangled into replacement characters on its way to the model.

// WsFrameView is one WebSocket frame of a replay entry or a stream.
type WsFrameView struct {
	ID           string `json:"id"`
	Direction    string `json:"direction"`
	Format       string `json:"format"`
	Length       int    `json:"length"`
	Body         string `json:"body"`
	BodyEncoding string `json:"bodyEncoding"`
	BodySize     int    `json:"bodySize"`
	Truncated    bool   `json:"truncated,omitempty"`
	CreatedAt    int64  `json:"createdAt,omitempty"`
}

// WsDraftView is an entry's pending message, rendered like a frame.
type WsDraftView struct {
	Direction    string `json:"direction"`
	Format       string `json:"format"`
	Body         string `json:"body"`
	BodyEncoding string `json:"bodyEncoding"`
	BodySize     int    `json:"bodySize"`
	Truncated    bool   `json:"truncated,omitempty"`
}

// renderWsFrame decodes a base64 Blob payload and slices it to limit bytes.
// encoding selects the representation, matching bodyEncoding on HTTP bodies:
// auto keeps UTF-8 text and base64-encodes binary payloads.
//
// In auto mode, text vs binary is decided on the full payload before slicing,
// and text slices cut on a UTF-8 rune boundary (httputil.RuneBoundary) so a
// multi-byte rune straddling limit never flips a text frame to base64 or emits
// a broken trailing character.
func renderWsFrame(
	raw string, limit int, encoding httputil.Encoding,
) (body, bodyEncoding string, size int, truncated bool) {
	payload := []byte(raw)
	if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil {
		payload = decoded
	}
	size = len(payload)

	mode := encoding
	if mode == "" || mode == httputil.EncodingAuto {
		if utf8.Valid(payload) {
			mode = httputil.EncodingText
		} else {
			mode = httputil.EncodingBase64
		}
	}

	if mode == httputil.EncodingBase64 {
		end := size
		if limit > 0 && end > limit {
			end = limit
		}
		return base64.StdEncoding.EncodeToString(payload[:end]), "base64", size, end < size
	}

	end := size
	if limit > 0 && end > limit {
		end = httputil.RuneBoundary(payload, limit)
	}
	return string(payload[:end]), "text", size, end < size
}

// encodeWsFrame turns an agent-supplied payload into the base64 Blob Caido
// stores. encoding is "text" (default) or "base64".
func encodeWsFrame(payload, encoding string) (string, error) {
	if encoding == "base64" {
		if _, err := base64.StdEncoding.DecodeString(payload); err != nil {
			return "", fmt.Errorf("payload is not valid base64: %w", err)
		}
		return payload, nil
	}
	return base64.StdEncoding.EncodeToString([]byte(payload)), nil
}
