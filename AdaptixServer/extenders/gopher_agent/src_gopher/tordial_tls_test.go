//go:build embedded_tor

package main

import (
	"strings"

	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"math/big"
	"net"
	"testing"
	"time"
)

// tlsSocksProxy wraps the mock SOCKS5 server in TLS 1.3 with a fresh self-signed cert and
// returns its address and the certificate's sha256 pin.
func tlsSocksProxy(t *testing.T) (addr, pin string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "cdn-edge.metrics-node.net"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"cdn-edge.metrics-node.net"}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	plain := socks5Proxy(t, "", "")
	_, port, _ := net.SplitHostPort(plain)
	// re-listen with TLS on the same port: close the plain listener by dialing? simpler: new listener
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS13})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveSocksConn(c, "")
		}
	}()
	_ = port
	return ln.Addr().String(), hex.EncodeToString(sum[:])
}

func TestDialUpstreamProxyTLS(t *testing.T) {
	echoAddr = echoServer(t)
	addr, pin := tlsSocksProxy(t)
	proxy := "socks5+tls://u:p@" + addr

	// correct pin: tunnel works end to end
	conn, err := dialUpstreamProxyPinned(proxy, pin, echoAddr)
	if err != nil {
		t.Fatalf("pinned dial: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("over-tls")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("over-tls"))
	if _, err := readFull(conn, buf); err != nil {
		t.Fatalf("echo: %v", err)
	}
	if string(buf) != "over-tls" {
		t.Fatalf("got %q", buf)
	}
	_ = conn.Close()

	// wrong pin: rejected before any SOCKS bytes are sent
	if _, err := dialUpstreamProxyPinned(proxy, "11"+pin[2:], echoAddr); err == nil {
		t.Fatal("wrong pin must fail")
	}
	// missing pin with an IP relay: refused before dialing
	if _, err := dialUpstreamProxyPinned(proxy, "", echoAddr); err == nil || !strings.Contains(err.Error(), "requires the relay certificate pin") {
		t.Fatalf("tls proxy by IP without pin must be refused, got %v", err)
	}
	// missing pin with a domain: CA verification (self-signed mock must fail with an unknown-authority error, not a pin error)
	if _, err := dialUpstreamProxyPinned("socks5+tls://relay.example.com:"+portOf(addr), "", echoAddr); err == nil || strings.Contains(err.Error(), "pin") {
		t.Fatalf("domain relay without pin must go through CA verification, got %v", err)
	}
	// malformed pin
	if _, err := dialUpstreamProxyPinned(proxy, "zz", echoAddr); err == nil {
		t.Fatal("malformed pin must fail")
	}
}

func readFull(conn net.Conn, buf []byte) (int, error) {
	n := 0
	for n < len(buf) {
		m, err := conn.Read(buf[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func portOf(addr string) string {
	_, port, _ := net.SplitHostPort(addr)
	return port
}
