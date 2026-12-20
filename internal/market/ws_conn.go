package market

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	xproxy "golang.org/x/net/proxy"
)

const (
	wsGUID            = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsMaxFramePayload = 1 << 20 // 1 MiB
)

// ---- minimal pure-Go RFC 6455 client with proxy support -------------------

type wsConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex
}

func dialWS(ctx context.Context, rawURL string, proxyFn func(*http.Request) (*url.URL, error)) (*wsConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	useTLS := false
	switch strings.ToLower(u.Scheme) {
	case "wss":
		useTLS = true
	case "ws":
	default:
		return nil, fmt.Errorf("unsupported websocket scheme %q", u.Scheme)
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if useTLS {
			port = "443"
		} else {
			port = "80"
		}
	}
	targetAddr := net.JoinHostPort(host, port)

	var proxyURL *url.URL
	if proxyFn != nil {
		probeScheme := "http"
		if useTLS {
			probeScheme = "https"
		}
		probeReq := &http.Request{URL: &url.URL{Scheme: probeScheme, Host: targetAddr}}
		if p, pErr := proxyFn(probeReq); pErr == nil {
			proxyURL = p
		}
	}

	rawConn, err := dialTunnel(ctx, targetAddr, proxyURL)
	if err != nil {
		return nil, err
	}

	conn := rawConn
	if useTLS {
		tlsConn := tls.Client(rawConn, &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = rawConn.Close()
			return nil, fmt.Errorf("ws tls handshake: %w", err)
		}
		conn = tlsConn
	}

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}

	var keyBytes [16]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	secKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	hostHeader := u.Host
	var reqBuf strings.Builder
	fmt.Fprintf(&reqBuf, "GET %s HTTP/1.1\r\n", path)
	fmt.Fprintf(&reqBuf, "Host: %s\r\n", hostHeader)
	reqBuf.WriteString("Upgrade: websocket\r\n")
	reqBuf.WriteString("Connection: Upgrade\r\n")
	fmt.Fprintf(&reqBuf, "Sec-WebSocket-Key: %s\r\n", secKey)
	reqBuf.WriteString("Sec-WebSocket-Version: 13\r\n")
	fmt.Fprintf(&reqBuf, "User-Agent: %s\r\n\r\n", browserUserAgent)

	if _, err := io.WriteString(conn, reqBuf.String()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	dummyReq, _ := http.NewRequest(http.MethodGet, rawURL, nil)
	resp, err := http.ReadResponse(br, dummyReq)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ws handshake response: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		_ = conn.Close()
		return nil, &statusError{Code: resp.StatusCode, Body: string(body)}
	}
	_ = resp.Body.Close()

	sum := sha1.Sum([]byte(secKey + wsGUID))
	wantAccept := base64.StdEncoding.EncodeToString(sum[:])
	if strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")) != wantAccept {
		_ = conn.Close()
		return nil, errors.New("ws handshake: invalid Sec-WebSocket-Accept")
	}

	_ = conn.SetDeadline(time.Time{})
	return &wsConn{conn: conn, br: br}, nil
}

// bufferedConn preserves any bytes already pre-read by a bufio.Reader during
// HTTP CONNECT negotiation (e.g. a coalesced TLS ServerHello) so they are
// delivered first to subsequent readers on the tunnel.
type bufferedConn struct {
	net.Conn
	br *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.br.Read(p)
}

func dialTunnel(ctx context.Context, targetAddr string, proxyURL *url.URL) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	if proxyURL == nil {
		return dialer.DialContext(ctx, "tcp", targetAddr)
	}
	switch strings.ToLower(proxyURL.Scheme) {
	case "socks5", "socks5h":
		d, err := xproxy.FromURL(proxyURL, dialer)
		if err != nil {
			return nil, fmt.Errorf("socks5 proxy: %w", err)
		}
		if cd, ok := d.(xproxy.ContextDialer); ok {
			return cd.DialContext(ctx, "tcp", targetAddr)
		}
		return d.Dial("tcp", targetAddr)
	case "http", "https":
		proxyAddr := proxyURL.Host
		if proxyURL.Port() == "" {
			if strings.EqualFold(proxyURL.Scheme, "https") {
				proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "443")
			} else {
				proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "80")
			}
		}
		conn, err := dialer.DialContext(ctx, "tcp", proxyAddr)
		if err != nil {
			return nil, fmt.Errorf("proxy dial: %w", err)
		}
		if strings.EqualFold(proxyURL.Scheme, "https") {
			tlsConn := tls.Client(conn, &tls.Config{
				ServerName: proxyURL.Hostname(),
				MinVersion: tls.VersionTLS12,
			})
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				_ = conn.Close()
				return nil, fmt.Errorf("proxy tls: %w", err)
			}
			conn = tlsConn
		}
		var req strings.Builder
		fmt.Fprintf(&req, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", targetAddr, targetAddr)
		if auth := proxyBasicAuth(proxyURL.User); auth != "" {
			fmt.Fprintf(&req, "Proxy-Authorization: Basic %s\r\n", auth)
		}
		req.WriteString("\r\n")
		if dl, ok := ctx.Deadline(); ok {
			_ = conn.SetDeadline(dl)
		} else {
			_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
		}
		if _, err := io.WriteString(conn, req.String()); err != nil {
			_ = conn.Close()
			return nil, err
		}
		br := bufio.NewReader(conn)
		connectReq := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: targetAddr}}
		resp, err := http.ReadResponse(br, connectReq)
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("proxy connect: %w", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			_ = conn.Close()
			return nil, &statusError{Code: resp.StatusCode, Body: "proxy CONNECT rejected"}
		}
		_ = conn.SetDeadline(time.Time{})
		if br.Buffered() > 0 {
			return &bufferedConn{Conn: conn, br: br}, nil
		}
		return conn, nil
	default:
		return dialer.DialContext(ctx, "tcp", targetAddr)
	}
}

// proxyBasicAuth encodes unescaped username:password credentials per RFC 7617.
// url.Userinfo.String() returns percent-encoded text and breaks passwords
// containing '@', ':' or '%'.
func proxyBasicAuth(u *url.Userinfo) string {
	if u == nil {
		return ""
	}
	username := u.Username()
	password, _ := u.Password()
	return base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
}

func (c *wsConn) Close() error {
	return c.conn.Close()
}

func (c *wsConn) WriteText(payload []byte) error {
	return c.writeFrame(0x1, payload)
}

func (c *wsConn) WritePing(payload []byte) error {
	return c.writeFrame(0x9, payload)
}

func (c *wsConn) WritePong(payload []byte) error {
	return c.writeFrame(0xA, payload)
}

func (c *wsConn) WriteClose() error {
	return c.writeFrame(0x8, nil)
}

// writeFrame sends one masked client-to-server RFC 6455 frame.
func (c *wsConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	hdr := make([]byte, 0, 14)
	hdr = append(hdr, 0x80|(opcode&0x0F))
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n < 65536:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, 0x80|127)
		hdr = append(hdr, ext[:]...)
	}
	hdr = append(hdr, mask[:]...)
	masked := make([]byte, n)
	for i, b := range payload {
		masked[i] = b ^ mask[i%4]
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.conn.Write(hdr); err != nil {
		return err
	}
	if len(masked) > 0 {
		if _, err := c.conn.Write(masked); err != nil {
			return err
		}
	}
	return nil
}

// ReadMessage reads the next complete text/binary WebSocket message,
// transparently answering server Ping frames and handling Pong/Close frames.
func (c *wsConn) ReadMessage(timeout time.Duration) ([]byte, error) {
	var assembled []byte
	inFragment := false
	for {
		if timeout > 0 {
			_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
		}
		fin, opcode, payload, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		if opcode >= 0x8 {
			if !fin {
				return nil, errors.New("ws protocol error: fragmented control frame")
			}
			if len(payload) > 125 {
				return nil, errors.New("ws protocol error: control frame payload too large")
			}
		}
		switch opcode {
		case 0x9: // Ping → echo payload as Pong
			_ = c.WritePong(payload)
			continue
		case 0xA: // Pong → heartbeat alive
			continue
		case 0x8: // Close
			_ = c.WriteClose()
			return nil, io.EOF
		case 0x1, 0x2:
			if inFragment {
				return nil, errors.New("ws protocol error: new data frame while fragmented message in progress")
			}
			assembled = append(assembled, payload...)
			if len(assembled) > wsMaxFramePayload {
				return nil, errors.New("ws message too large")
			}
			if fin {
				return assembled, nil
			}
			inFragment = true
		case 0x0:
			if !inFragment {
				return nil, errors.New("ws protocol error: unexpected continuation frame")
			}
			assembled = append(assembled, payload...)
			if len(assembled) > wsMaxFramePayload {
				return nil, errors.New("ws message too large")
			}
			if fin {
				return assembled, nil
			}
		default:
			return nil, fmt.Errorf("ws protocol error: unsupported opcode 0x%x", opcode)
		}
	}
}

func (c *wsConn) readFrame() (bool, byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin := hdr[0]&0x80 != 0
	opcode := hdr[0] & 0x0F
	masked := hdr[1]&0x80 != 0
	length := uint64(hdr[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > wsMaxFramePayload {
		return false, 0, nil, errors.New("ws frame exceeds max size")
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(c.br, payload); err != nil {
			return false, 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
	}
	return fin, opcode, payload, nil
}
