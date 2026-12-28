package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// socksAddr returns the profile's SOCKS5 proxy address ("host:port") with defaults applied.
func socksAddr() string {
	h := profile.TorSocksHost
	if h == "" {
		h = "127.0.0.1"
	}
	p := profile.TorSocksPort
	if p == 0 {
		p = 9050
	}
	return net.JoinHostPort(h, strconv.Itoa(p))
}

// dialTCP connects to addr ("host:port"): through the profile's SOCKS5 proxy when Tor
// mode is enabled, otherwise a direct IPv4 TCP connection.
func dialTCP(ctx context.Context, addr string) (net.Conn, error) {
	if viaSocks(addr) {
		return socks5Dial(ctx, socksAddr(), addr)
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp4", addr)
}

// viaSocks reports whether addr must be dialed through the SOCKS5 proxy: always for .onion
// addresses (only Tor resolves them), otherwise only in tor_enabled mode. The on-chain
// endpoint list may therefore mix onion and clearnet (wss://domain) callbacks.
func viaSocks(addr string) bool {
	if profile.TorEnabled {
		return true
	}
	h, _, err := net.SplitHostPort(addr)
	return err == nil && strings.HasSuffix(strings.ToLower(h), ".onion")
}

// dialTLS is dialTCP followed by the gopher's mutual-TLS handshake (client cert, CA pin, skip CN check).
func dialTLS(ctx context.Context, addr string) (net.Conn, error) {
	cert, err := tls.X509KeyPair(profile.SslCert, profile.SslKey)
	if err != nil {
		return nil, err
	}
	caCertPool := x509.NewCertPool()
	caCertPool.AppendCertsFromPEM(profile.CaCert)
	raw, err := dialTCP(ctx, addr)
	if err != nil {
		return nil, err
	}
	tc := tls.Client(raw, &tls.Config{
		Certificates:       []tls.Certificate{cert},
		RootCAs:            caCertPool,
		InsecureSkipVerify: true,
	})
	if err := tc.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return tc, nil
}

// socks5Dial connects to addr ("host:port") through the SOCKS5 proxy at socksAddr ("host:port").
// The target is sent as a domain name (ATYP 3) so Tor resolves .onion addresses itself.
func socks5Dial(ctx context.Context, socksAddr, addr string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("socks5: bad target %q: %w", addr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("socks5: bad port %q", portStr)
	}
	if len(host) == 0 || len(host) > 255 {
		return nil, errors.New("socks5: bad host length")
	}
	d := net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp4", socksAddr)
	if err != nil {
		return nil, fmt.Errorf("socks5: dial proxy: %w", err)
	}
	// Tor's first contact with an onion can take 30-60s (descriptor fetch through slow
	// relays/proxies), so the SOCKS5 CONNECT gets a generous handshake deadline.
	deadline := time.Now().Add(60 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	if err := socks5Handshake(conn, host, port); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func socks5Handshake(c net.Conn, host string, port int) error {
	if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil { // no auth
		return err
	}
	rep := make([]byte, 2)
	if _, err := io.ReadFull(c, rep); err != nil {
		return err
	}
	if rep[0] != 0x05 || rep[1] != 0x00 {
		return errors.New("socks5: no acceptable auth method")
	}
	req := make([]byte, 0, 7+len(host))
	req = append(req, 0x05, 0x01, 0x00, 0x03, byte(len(host)))
	req = append(req, host...)
	var p [2]byte
	binary.BigEndian.PutUint16(p[:], uint16(port))
	req = append(req, p[0], p[1])
	if _, err := c.Write(req); err != nil {
		return err
	}
	h := make([]byte, 4)
	if _, err := io.ReadFull(c, h); err != nil {
		return err
	}
	if h[0] != 0x05 || h[1] != 0x00 {
		return fmt.Errorf("socks5: connect failed (rep=%d)", h[1])
	}
	skip := 0
	switch h[3] {
	case 0x01:
		skip = 4
	case 0x04:
		skip = 16
	case 0x03:
		l := make([]byte, 1)
		if _, err := io.ReadFull(c, l); err != nil {
			return err
		}
		skip = int(l[0])
	default:
		return errors.New("socks5: bad ATYP in reply")
	}
	if _, err := io.ReadFull(c, make([]byte, skip+2)); err != nil { // bound addr + port
		return err
	}
	return nil
}
