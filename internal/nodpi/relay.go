package nodpi

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultListenAddr = "127.0.0.1:12346"
	AutoHostsMax      = 500
	ProbeTimeout      = 7 * time.Second
	RetryTimeout      = 8 * time.Second
	DialTimeout       = 10 * time.Second
	ReadFirstTimeout  = 30 * time.Second
	ReadBodyTimeout   = 5 * time.Second
)

var defaultHosts = []string{
	"discord.com",
	"discord.gg",
	"discordapp.com",
	"discordapp.net",
	"discord.media",
	"discordcdn.com",
	"discord.co",
	"discordstatus.com",
	"discord.gift",
	"discord.new",
	"discordsays.com",
}

var bypassHosts = []string{
	"ppy.sh",
}

type Relay struct {
	ListenAddr   string
	UpstreamURL  string // "", "http://host:port", or "socks5://host:port"
	ProbeTimeout time.Duration
	RetryTimeout time.Duration
	Logger       *log.Logger

	mu        sync.RWMutex
	autoHosts map[string]struct{}
}

func NewRelay(listenAddr, upstreamURL string) *Relay {
	if listenAddr == "" {
		listenAddr = DefaultListenAddr
	}
	return &Relay{
		ListenAddr:   listenAddr,
		UpstreamURL:  upstreamURL,
		ProbeTimeout: ProbeTimeout,
		RetryTimeout: RetryTimeout,
		autoHosts:    make(map[string]struct{}),
	}
}

func (r *Relay) logf(format string, args ...any) {
	if r.Logger != nil {
		r.Logger.Printf(format, args...)
	}
}

func (r *Relay) Serve(ln net.Listener) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go r.handleClient(c)
	}
}

func (r *Relay) ListenAndServe() error {
	ln, err := net.Listen("tcp", r.ListenAddr)
	if err != nil {
		return err
	}
	defer ln.Close()
	r.logf("nodpi relay listening on %s (upstream=%q)", r.ListenAddr, r.UpstreamURL)
	return r.Serve(ln)
}

func (r *Relay) HasAutoHost(sni string) bool {
	k := strings.TrimSuffix(strings.ToLower(sni), ".")
	r.mu.RLock()
	_, ok := r.autoHosts[k]
	r.mu.RUnlock()
	return ok
}

func (r *Relay) addAutoHost(sni string) {
	k := strings.TrimSuffix(strings.ToLower(sni), ".")
	if k == "" {
		return
	}
	r.mu.Lock()
	if len(r.autoHosts) < AutoHostsMax {
		r.autoHosts[k] = struct{}{}
	}
	r.mu.Unlock()
}

func (r *Relay) hostMatches(sni string) bool {
	if sni == "" {
		return false
	}
	if r.HasAutoHost(sni) {
		return true
	}
	return sniIn(sni, defaultHosts)
}

func sniIn(sni string, hosts []string) bool {
	if sni == "" {
		return false
	}
	s := strings.TrimSuffix(strings.ToLower(sni), ".")
	for _, h := range hosts {
		if s == h || strings.HasSuffix(s, "."+h) {
			return true
		}
	}
	return false
}

// ParseSNI extracts the Server Name Indication from a TLS ClientHello record.
func ParseSNI(data []byte) string {
	if len(data) < 43 || data[0] != 0x16 || data[1] != 0x03 {
		return ""
	}
	recLen := int(binary.BigEndian.Uint16(data[3:5]))
	if len(data) < 5+recLen || data[5] != 0x01 {
		return ""
	}
	p := 43
	if p >= len(data) {
		return ""
	}
	p += 1 + int(data[p])
	if p+2 > len(data) {
		return ""
	}
	p += 2 + int(binary.BigEndian.Uint16(data[p:p+2]))
	if p >= len(data) {
		return ""
	}
	p += 1 + int(data[p])
	if p+2 > len(data) {
		return ""
	}
	extEnd := p + 2 + int(binary.BigEndian.Uint16(data[p:p+2]))
	p += 2
	for p+4 <= extEnd && p+4 <= len(data) {
		etype := binary.BigEndian.Uint16(data[p : p+2])
		elen := int(binary.BigEndian.Uint16(data[p+2 : p+4]))
		p += 4
		if etype == 0 && p+elen <= len(data) {
			q := p + 2
			for q+3 <= p+elen {
				ntype := data[q]
				nlen := int(binary.BigEndian.Uint16(data[q+1 : q+3]))
				if ntype == 0 && q+3+nlen <= p+elen {
					return string(data[q+3 : q+3+nlen])
				}
				q += 3 + nlen
			}
		}
		p += elen
	}
	return ""
}

// SplitTLS splits a single TLS handshake record into two records at cut bytes.
func SplitTLS(data []byte, cut int) []byte {
	if cut <= 0 || len(data) < 5+cut+1 || data[0] != 0x16 || data[1] != 0x03 {
		return data
	}
	recLen := int(binary.BigEndian.Uint16(data[3:5]))
	if len(data) < 5+recLen || cut >= recLen {
		return data
	}
	ver1, ver2 := data[1], data[2]
	payload := data[5 : 5+recLen]
	rest := data[5+recLen:]

	out := make([]byte, 0, len(data)+5)
	out = append(out, 0x16, ver1, ver2, byte(cut>>8), byte(cut))
	out = append(out, payload[:cut]...)
	rem := len(payload) - cut
	out = append(out, 0x16, ver1, ver2, byte(rem>>8), byte(rem))
	out = append(out, payload[cut:]...)
	out = append(out, rest...)
	return out
}

func (r *Relay) handleClient(client net.Conn) {
	defer client.Close()
	if tc, ok := client.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}

	target, err := socks5ServerHandshake(client)
	if err != nil {
		return
	}

	first, err := readFirstRecord(client)
	if err != nil || len(first) == 0 {
		return
	}

	sni := ParseSNI(first)
	if r.hostMatches(sni) {
		up, err := r.dialTarget(target)
		if err != nil {
			return
		}
		defer up.Close()
		if _, err := up.Write(SplitTLS(first, 2)); err != nil {
			return
		}
		pipeBoth(client, up)
		return
	}

	up, err := r.dialTarget(target)
	if err != nil {
		return
	}
	if _, err := up.Write(first); err != nil {
		up.Close()
		return
	}

	if sni != "" && !sniIn(sni, bypassHosts) {
		buf := make([]byte, 16384)
		_ = up.SetReadDeadline(time.Now().Add(r.ProbeTimeout))
		n, err := up.Read(buf)
		_ = up.SetReadDeadline(time.Time{})
		if err == nil && n > 0 {
			defer up.Close()
			if _, werr := client.Write(buf[:n]); werr != nil {
				return
			}
			pipeBoth(client, up)
			return
		}
		up.Close()

		up2, err := r.dialTarget(target)
		if err != nil {
			return
		}
		defer up2.Close()
		if _, err := up2.Write(SplitTLS(first, 2)); err != nil {
			return
		}
		_ = up2.SetReadDeadline(time.Now().Add(r.RetryTimeout))
		n, err = up2.Read(buf)
		_ = up2.SetReadDeadline(time.Time{})
		if err != nil || n == 0 {
			return
		}
		if buf[0] == 0x16 {
			r.addAutoHost(sni)
			r.logf("auto-learned DPI host: %s", sni)
		}
		if _, err := client.Write(buf[:n]); err != nil {
			return
		}
		pipeBoth(client, up2)
		return
	}

	defer up.Close()
	pipeBoth(client, up)
}

func readFirstRecord(c net.Conn) ([]byte, error) {
	hdr := make([]byte, 5)
	_ = c.SetReadDeadline(time.Now().Add(ReadFirstTimeout))
	n, err := io.ReadFull(c, hdr)
	_ = c.SetReadDeadline(time.Time{})
	if n == 0 {
		return nil, err
	}
	if err != nil {
		return hdr[:n], nil
	}
	if hdr[0] == 0x16 && hdr[1] == 0x03 {
		recLen := int(binary.BigEndian.Uint16(hdr[3:5]))
		if recLen >= 1 && recLen <= 16384 {
			body := make([]byte, recLen)
			_ = c.SetReadDeadline(time.Now().Add(ReadBodyTimeout))
			bn, _ := io.ReadFull(c, body)
			_ = c.SetReadDeadline(time.Time{})
			return append(hdr, body[:bn]...), nil
		}
	}
	return hdr, nil
}

func (r *Relay) dialTarget(target string) (net.Conn, error) {
	if r.UpstreamURL == "" {
		c, err := net.DialTimeout("tcp", target, DialTimeout)
		if err != nil {
			return nil, err
		}
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		return c, nil
	}

	u, err := url.Parse(r.UpstreamURL)
	if err != nil {
		return nil, err
	}
	switch u.Scheme {
	case "http":
		return dialViaHTTPConnect(u.Host, target)
	case "socks5":
		return dialViaSOCKS5(u.Host, target)
	default:
		return nil, fmt.Errorf("unsupported upstream scheme: %s", u.Scheme)
	}
}

func dialViaHTTPConnect(proxyAddr, target string) (net.Conn, error) {
	c, err := net.DialTimeout("tcp", proxyAddr, DialTimeout)
	if err != nil {
		return nil, err
	}
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	_ = c.SetDeadline(time.Now().Add(DialTimeout))
	req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	if _, err := c.Write([]byte(req)); err != nil {
		c.Close()
		return nil, err
	}
	br := bufio.NewReader(c)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		c.Close()
		return nil, err
	}
	if !strings.Contains(statusLine, " 200 ") {
		c.Close()
		return nil, fmt.Errorf("HTTP CONNECT failed: %s", strings.TrimSpace(statusLine))
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			c.Close()
			return nil, err
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	_ = c.SetDeadline(time.Time{})
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: c, r: br}, nil
	}
	return c, nil
}

func dialViaSOCKS5(proxyAddr, target string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, err
	}

	c, err := net.DialTimeout("tcp", proxyAddr, DialTimeout)
	if err != nil {
		return nil, err
	}
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	_ = c.SetDeadline(time.Now().Add(DialTimeout))

	if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		c.Close()
		return nil, err
	}
	greet := make([]byte, 2)
	if _, err := io.ReadFull(c, greet); err != nil || greet[0] != 0x05 || greet[1] != 0x00 {
		c.Close()
		return nil, errors.New("socks5 greeting failed")
	}

	req := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			req = append(req, 0x01)
			req = append(req, v4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			c.Close()
			return nil, errors.New("socks5 domain too long")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	req = append(req, byte(port>>8), byte(port))
	if _, err := c.Write(req); err != nil {
		c.Close()
		return nil, err
	}

	hdr := make([]byte, 4)
	if _, err := io.ReadFull(c, hdr); err != nil || hdr[0] != 0x05 || hdr[1] != 0x00 {
		c.Close()
		return nil, errors.New("socks5 connect failed")
	}
	switch hdr[3] {
	case 0x01:
		_, err = io.ReadFull(c, make([]byte, 6))
	case 0x03:
		lb := make([]byte, 1)
		if _, err = io.ReadFull(c, lb); err == nil {
			_, err = io.ReadFull(c, make([]byte, int(lb[0])+2))
		}
	case 0x04:
		_, err = io.ReadFull(c, make([]byte, 18))
	default:
		err = errors.New("socks5 invalid atyp")
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	_ = c.SetDeadline(time.Time{})
	return c, nil
}

func socks5ServerHandshake(c net.Conn) (string, error) {
	_ = c.SetDeadline(time.Now().Add(DialTimeout))
	defer c.SetDeadline(time.Time{})

	hdr := make([]byte, 2)
	if _, err := io.ReadFull(c, hdr); err != nil || hdr[0] != 0x05 {
		return "", errors.New("not socks5")
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(c, methods); err != nil {
		return "", err
	}
	if _, err := c.Write([]byte{0x05, 0x00}); err != nil {
		return "", err
	}

	req := make([]byte, 4)
	if _, err := io.ReadFull(c, req); err != nil || req[0] != 0x05 || req[1] != 0x01 {
		_, _ = c.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return "", errors.New("unsupported socks5 command")
	}

	var host string
	switch req[3] {
	case 0x01:
		ip := make([]byte, 4)
		if _, err := io.ReadFull(c, ip); err != nil {
			return "", err
		}
		host = net.IP(ip).String()
	case 0x03:
		lb := make([]byte, 1)
		if _, err := io.ReadFull(c, lb); err != nil {
			return "", err
		}
		dom := make([]byte, int(lb[0]))
		if _, err := io.ReadFull(c, dom); err != nil {
			return "", err
		}
		host = string(dom)
	case 0x04:
		ip := make([]byte, 16)
		if _, err := io.ReadFull(c, ip); err != nil {
			return "", err
		}
		host = net.IP(ip).String()
	default:
		_, _ = c.Write([]byte{0x05, 0x08, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return "", errors.New("unsupported atyp")
	}

	pb := make([]byte, 2)
	if _, err := io.ReadFull(c, pb); err != nil {
		return "", err
	}
	port := int(binary.BigEndian.Uint16(pb))

	if _, err := c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

func pipeBoth(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	copyHalf := func(dst, src net.Conn) {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		if tc, ok := dst.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}
	go copyHalf(a, b)
	go copyHalf(b, a)
	wg.Wait()
}
