package http

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// Probe only the RFC 6455 opening handshake. Never wait for application data
// from the upgraded connection.
func prepareWebSocket(req *http.Request) {
	var nonce [16]byte
	rand.Read(nonce[:])
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString(nonce[:]))
	req.Header.Set("Sec-WebSocket-Version", "13")
}

func webSocketAccept(key string) string {
	hash := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(hash[:])
}

func checkWebSocket(req *http.Request, resp *http.Response) error {
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Errorf("WebSocket upgrade returned HTTP %d (expected 101)", resp.StatusCode)
	}
	if !httpguts.HeaderValuesContainsToken(resp.Header.Values("Connection"), "upgrade") ||
		!httpguts.HeaderValuesContainsToken(resp.Header.Values("Upgrade"), "websocket") {
		return fmt.Errorf("invalid WebSocket Upgrade or Connection header")
	}
	accept := resp.Header.Values("Sec-WebSocket-Accept")
	if len(accept) != 1 || accept[0] != webSocketAccept(req.Header.Get("Sec-WebSocket-Key")) {
		return fmt.Errorf("invalid Sec-WebSocket-Accept")
	}
	if len(resp.Header.Values("Sec-WebSocket-Extensions")) > 0 {
		return fmt.Errorf("unexpected WebSocket extension")
	}
	if selected := resp.Header.Values("Sec-WebSocket-Protocol"); len(selected) > 0 {
		for _, offer := range req.Header.Values("Sec-WebSocket-Protocol") {
			for _, protocol := range strings.Split(offer, ",") {
				if len(selected) == 1 && selected[0] != "" && selected[0] == strings.TrimSpace(protocol) {
					return nil
				}
			}
		}
		return fmt.Errorf("unexpected WebSocket subprotocol")
	}
	return nil
}
