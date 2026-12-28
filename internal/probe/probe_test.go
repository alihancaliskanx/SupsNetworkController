package probe

import (
	"io"
	"net"
	"testing"
	"time"
)

func TestSOCKS5UDPSupported(t *testing.T) {
	t.Run("supported", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()

		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			buf := make([]byte, 3)
			if _, err := io.ReadFull(c, buf); err != nil {
				return
			}
			_, _ = c.Write([]byte{0x05, 0x00})
			req := make([]byte, 10)
			if _, err := io.ReadFull(c, req); err != nil {
				return
			}
			_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0x1f, 0x90})
		}()

		if !SOCKS5UDPSupported(ln.Addr().String(), time.Second) {
			t.Fatal("expected SOCKS5 UDP to be supported")
		}
	})

	t.Run("http-only rejected", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()

		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			_, _ = c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n"))
		}()

		if SOCKS5UDPSupported(ln.Addr().String(), time.Second) {
			t.Fatal("expected HTTP-only server not to support SOCKS5 UDP")
		}
	})
}
