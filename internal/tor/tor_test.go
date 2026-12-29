package tor

import (
	"bufio"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestControlPortCookieAuthAndNewIP(t *testing.T) {
	dir := t.TempDir()
	cookieBytes := []byte("0123456789abcdef0123456789abcdef")
	cookiePath := filepath.Join(dir, "tor_control_auth_cookie")
	if err := os.WriteFile(cookiePath, cookieBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	expectedAuth := "AUTHENTICATE " + hex.EncodeToString(cookieBytes)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		sc := bufio.NewScanner(c)
		authed := false
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			switch {
			case line == expectedAuth:
				authed = true
				_, _ = c.Write([]byte("250 OK\r\n"))
			case authed && line == "SIGNAL NEWNYM":
				_, _ = c.Write([]byte("250 OK\r\n"))
			case line == "QUIT":
				_, _ = c.Write([]byte("250 closing connection\r\n"))
				return
			default:
				_, _ = c.Write([]byte("515 Bad command\r\n"))
				return
			}
		}
	}()

	m := NewManager(dir)
	m.ControlAddr = ln.Addr().String()
	if err := m.NewIP(); err != nil {
		t.Fatalf("NewIP failed: %v", err)
	}
}

func TestWriteTorrc(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	if err := m.WriteTorrc("proxy", "192.168.49.1:8000"); err != nil {
		t.Fatal(err)
	}
	if m.ExitState() != "proxy" {
		t.Fatalf("expected proxy exit state, got %s", m.ExitState())
	}
	if err := m.WriteTorrc("direct", ""); err != nil {
		t.Fatal(err)
	}
	if m.ExitState() != "direct" {
		t.Fatalf("expected direct exit state, got %s", m.ExitState())
	}
}
