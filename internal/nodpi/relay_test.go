package nodpi

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func buildClientHello(sni string) []byte {
	var ext []byte
	if sni != "" {
		nameBytes := []byte(sni)
		// server_name entry: type(0) + len + name
		entry := make([]byte, 3+len(nameBytes))
		entry[0] = 0
		binary.BigEndian.PutUint16(entry[1:3], uint16(len(nameBytes)))
		copy(entry[3:], nameBytes)

		list := make([]byte, 2+len(entry))
		binary.BigEndian.PutUint16(list[0:2], uint16(len(entry)))
		copy(list[2:], entry)

		ext = make([]byte, 4+len(list))
		binary.BigEndian.PutUint16(ext[0:2], 0) // SNI extension type
		binary.BigEndian.PutUint16(ext[2:4], uint16(len(list)))
		copy(ext[4:], list)
	}

	var body []byte
	body = append(body, 0x03, 0x03)              // client version
	body = append(body, make([]byte, 32)...)     // random
	body = append(body, 0x00)                    // session id len
	body = append(body, 0x00, 0x02, 0x13, 0x01)  // cipher suites
	body = append(body, 0x01, 0x00)              // compression methods
	extLen := make([]byte, 2)
	binary.BigEndian.PutUint16(extLen, uint16(len(ext)))
	body = append(body, extLen...)
	body = append(body, ext...)

	hs := make([]byte, 4+len(body))
	hs[0] = 0x01 // ClientHello
	hs[1] = byte(len(body) >> 16)
	hs[2] = byte(len(body) >> 8)
	hs[3] = byte(len(body))
	copy(hs[4:], body)

	rec := make([]byte, 5+len(hs))
	rec[0] = 0x16
	rec[1] = 0x03
	rec[2] = 0x01
	binary.BigEndian.PutUint16(rec[3:5], uint16(len(hs)))
	copy(rec[5:], hs)
	return rec
}

func TestParseSNIAndSplitTLS(t *testing.T) {
	ch := buildClientHello("gateway.discord.gg")
	if got := ParseSNI(ch); got != "gateway.discord.gg" {
		t.Fatalf("expected gateway.discord.gg, got %q", got)
	}

	split := SplitTLS(ch, 2)
	if len(split) != len(ch)+5 {
		t.Fatalf("expected split length %d, got %d", len(ch)+5, len(split))
	}
	if split[0] != 0x16 || binary.BigEndian.Uint16(split[3:5]) != 2 {
		t.Fatalf("first split record header invalid: %x", split[:5])
	}
	second := split[7:]
	origPayloadLen := int(binary.BigEndian.Uint16(ch[3:5]))
	if second[0] != 0x16 || int(binary.BigEndian.Uint16(second[3:5])) != origPayloadLen-2 {
		t.Fatalf("second split record header invalid: %x", second[:5])
	}
}

func TestRelayAutoLearnsDPIHost(t *testing.T) {
	// Simulated DPI server: drops unsplit ClientHello, replies ServerHello to split ClientHello.
	dstLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer dstLn.Close()

	go func() {
		for {
			c, err := dstLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 4096)
				_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
				n, err := conn.Read(buf)
				if err != nil || n < 5 {
					return
				}
				recLen := binary.BigEndian.Uint16(buf[3:5])
				if recLen == 2 {
					// Split ClientHello accepted -> send TLS ServerHello record header.
					_, _ = conn.Write([]byte{0x16, 0x03, 0x03, 0x00, 0x02, 0x02, 0x00})
				}
				// Unsplit -> close immediately (simulates DPI RST/EOF).
			}(c)
		}
	}()

	relayLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer relayLn.Close()

	relay := NewRelay(relayLn.Addr().String(), "")
	relay.ProbeTimeout = 500 * time.Millisecond
	relay.RetryTimeout = 2 * time.Second
	go relay.Serve(relayLn)

	// Connect to relay via SOCKS5 targeting dstLn.
	c, err := dialViaSOCKS5(relayLn.Addr().String(), dstLn.Addr().String())
	if err != nil {
		t.Fatalf("socks5 dial to relay failed: %v", err)
	}
	defer c.Close()

	ch := buildClientHello("blocked.example.com")
	if _, err := c.Write(ch); err != nil {
		t.Fatal(err)
	}

	resp := make([]byte, 7)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(c, resp); err != nil {
		t.Fatalf("expected ServerHello after auto-retry, got err: %v", err)
	}
	if !bytes.Equal(resp, []byte{0x16, 0x03, 0x03, 0x00, 0x02, 0x02, 0x00}) {
		t.Fatalf("unexpected response: %x", resp)
	}
	if !relay.HasAutoHost("blocked.example.com") {
		t.Fatal("expected blocked.example.com to be added to AUTO_HOSTS")
	}
}
