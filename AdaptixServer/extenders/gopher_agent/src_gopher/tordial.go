//go:build embedded_tor

package main

// Upstream dialer for the embedded Tor client: every connection (directory bootstrap and
// relay links) can go through a SOCKS5 or HTTP CONNECT proxy, e.g. a relay node we run
// abroad when the target cannot reach the Tor network directly.

import (
	"bufio"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// embeddedTorDial returns the dialer for the embedded client: nil (direct) when no upstream
// proxy is configured, otherwise "socks5://[user:pass@]host:port" or "http://host:port".
func embeddedTorDial(proxy string) func(addr string) (net.Conn, error) {
	proxy = strings.TrimSpace(proxy)
	if proxy == "" {
		return nil
	}
	return func(addr string) (net.Conn, error) {
		conn, err := dialUpstreamProxy(proxy, addr)
		if err != nil {
			return nil, fmt.Errorf("embedded tor: via %s: %w", proxy, err)
		}
		return conn, nil
	}
}

// dialUpstreamProxy connects to addr through proxy; the returned connection is already
// tunnelled to addr (the Tor handshake then runs end-to-end over it).
func dialUpstreamProxy(proxy, addr string) (net.Conn, error) {
	kind, target := "socks5", proxy
	if i := strings.Index(proxy, "://"); i >= 0 {
		kind, target = strings.ToLower(proxy[:i]), proxy[i+3:]
	}
	if kind != "socks5" && kind != "http" {
		return nil, fmt.Errorf("unsupported proxy scheme %q", kind)
	}
	user, pass := "", ""
	if at := strings.LastIndex(target, "@"); at >= 0 {
		creds := target[:at]
		target = target[at+1:]
		if c := strings.Index(creds, ":"); c >= 0 {
			user, pass = creds[:c], creds[c+1:]
		}
	}
	if _, _, err := net.SplitHostPort(target); err != nil {
		return nil, fmt.Errorf("proxy must be host:port: %w", err)
	}
	conn, err := net.DialTimeout("tcp", target, 30*time.Second)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	if kind == "socks5" {
		err = socks5HandshakeAuth(conn, user, pass, addr)
	} else {
		err = httpConnectHandshake(conn, user, pass, addr)
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func httpConnectHandshake(conn net.Conn, user, pass, addr string) error {
	req := "CONNECT " + addr + " HTTP/1.1\r\nHost: " + addr + "\r\nProxy-Connection: keep-alive\r\n"
	if user != "" || pass != "" {
		req += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass)) + "\r\n"
	}
	req += "\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		return err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "CONNECT"})
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("proxy CONNECT %s", resp.Status)
	}
	return nil
}

// socks5HandshakeAuth does the greeting (user/pass when given) and CONNECT to addr; host names
// are sent as ATYP 3 so the proxy resolves them.
func socks5HandshakeAuth(conn net.Conn, user, pass, addr string) error {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	port, _ := strconv.Atoi(portStr)
	methods := []byte{0x00}
	if user != "" || pass != "" {
		methods = []byte{0x00, 0x02}
	}
	if _, err := conn.Write(append([]byte{0x05, byte(len(methods))}, methods...)); err != nil {
		return err
	}
	rep := make([]byte, 2)
	if _, err := io.ReadFull(conn, rep); err != nil {
		return err
	}
	if rep[0] != 0x05 || (rep[1] != 0x00 && rep[1] != 0x02) {
		return fmt.Errorf("socks5 greeting rep=%x", rep)
	}
	if rep[1] == 0x02 {
		if user == "" && pass == "" {
			return errors.New("socks5 proxy requires user/password")
		}
		a := append([]byte{0x01, byte(len(user))}, []byte(user)...)
		a = append(a, byte(len(pass)))
		a = append(a, []byte(pass)...)
		if _, err := conn.Write(a); err != nil {
			return err
		}
		if _, err := io.ReadFull(conn, rep); err != nil {
			return err
		}
		if rep[1] != 0x00 {
			return errors.New("socks5 auth failed")
		}
	}
	req := append([]byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}, []byte(host)...)
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		return err
	}
	h := make([]byte, 4)
	if _, err := io.ReadFull(conn, h); err != nil {
		return err
	}
	if h[1] != 0x00 {
		return fmt.Errorf("socks5 connect rep=%d", h[1])
	}
	skip := 0
	switch h[3] {
	case 0x01:
		skip = 4 + 2
	case 0x04:
		skip = 16 + 2
	case 0x03:
		l := make([]byte, 1)
		if _, err := io.ReadFull(conn, l); err != nil {
			return err
		}
		skip = int(l[0]) + 2
	}
	if skip > 0 {
		if _, err := io.ReadFull(conn, make([]byte, skip)); err != nil {
			return err
		}
	}
	return nil
}
