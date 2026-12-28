package probe

import (
	"io"
	"net"
	"time"
)

const DefaultTimeout = 2 * time.Second

func Reachable(addr string, timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	c, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// SOCKS5UDPSupported checks whether the proxy accepts a SOCKS5 no-auth
// handshake followed by a UDP ASSOCIATE request (RFC 1928).
func SOCKS5UDPSupported(addr string, timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	c, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return false
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))

	if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return false
	}
	greeting := make([]byte, 2)
	if _, err := io.ReadFull(c, greeting); err != nil {
		return false
	}
	if greeting[0] != 0x05 || greeting[1] != 0x00 {
		return false
	}

	req := []byte{0x05, 0x03, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	if _, err := c.Write(req); err != nil {
		return false
	}
	resp := make([]byte, 4)
	if _, err := io.ReadFull(c, resp); err != nil {
		return false
	}
	return resp[0] == 0x05 && resp[1] == 0x00
}
