package tcp

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestConnectPreservesTunnelData(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	client.SetDeadline(time.Now().Add(5 * time.Second))
	payload := bytes.Repeat([]byte("banner\n"), 12000)
	go func() {
		defer server.Close()
		if _, err := http.ReadRequest(bufio.NewReader(server)); err == nil {
			// One write guarantees read-ahead. The payload exceeds the header limit.
			server.Write(append([]byte("HTTP/1.1 200 OK\r\n\r\n"), payload...))
		}
	}()
	tunnel, err := connect(client, "target.invalid:1234", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(tunnel)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("read %d of %d bytes from the tunnel: %v", len(got), len(payload), err)
	}
}
