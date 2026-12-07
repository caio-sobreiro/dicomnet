package client

import (
	"io"
	"net"
	"testing"
	"time"
)

// An association that stays active for longer than the timeout must not expire.
func TestTimeoutConnRenewsDeadline(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	conn := &timeoutConn{Conn: clientConn, readTimeout: 200 * time.Millisecond, writeTimeout: time.Second}
	go func() {
		for range 6 {
			time.Sleep(50 * time.Millisecond)
			if _, err := serverConn.Write([]byte{1}); err != nil {
				return
			}
		}
	}()

	for i := range 6 {
		if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
}
