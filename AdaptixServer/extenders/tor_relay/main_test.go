package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"io"
	"math/big"
	"net"
	"testing"
	"time"
)

func startRelay(t *testing.T, tlsCfg *tls.Config, user, pass string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if tlsCfg != nil {
		ln = tls.NewListener(ln, tlsCfg)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c, user, pass)
		}
	}()
	return ln.Addr().String()
}

func selfSigned(t *testing.T) (tls.Config, string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "relay.example.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"relay.example.com"}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	d := time.Minute
	idle = &d
	return tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}, hex.EncodeToString(sum[:])
}

func echo(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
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
			go func(c net.Conn) { _, _ = io.Copy(c, c); c.Close() }(c)
		}
	}()
	return ln.Addr().String()
}

func socksConnect(t *testing.T, c net.Conn, user, pass, addr string) {
	t.Helper()
	h, p, _ := net.SplitHostPort(addr)
	var port int
	for _, ch := range p {
		port = port*10 + int(ch-'0')
	}
	methods := []byte{0x00}
	if user != "" {
		methods = []byte{0x00, 0x02}
	}
	if _, err := c.Write(append([]byte{5, byte(len(methods))}, methods...)); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c)
	rep := make([]byte, 2)
	if _, err := io.ReadFull(r, rep); err != nil {
		t.Fatal(err)
	}
	if user != "" {
		if rep[1] != 0x02 {
			t.Fatalf("relay must pick user/pass auth, got %x", rep)
		}
		a := append([]byte{1, byte(len(user))}, []byte(user)...)
		a = append(a, byte(len(pass)))
		a = append(a, []byte(pass)...)
		if _, err := c.Write(a); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(r, rep); err != nil || rep[1] != 0 {
			t.Fatalf("auth: %v %x", err, rep)
		}
	}
	req := append([]byte{5, 1, 0, 3, byte(len(h))}, []byte(h)...)
	req = append(req, byte(port>>8), byte(port))
	if _, err := c.Write(req); err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(r, head); err != nil {
		t.Fatal(err)
	}
	if head[1] != 0 {
		t.Fatalf("connect rep=%d", head[1])
	}
	rest := map[byte]int{1: 6, 4: 18}[head[3]]
	if head[3] == 3 {
		l := make([]byte, 1)
		_, _ = io.ReadFull(r, l)
		rest = int(l[0]) + 2
	}
	if _, err := io.ReadFull(r, make([]byte, rest)); err != nil {
		t.Fatal(err)
	}
}

func TestRelayTLSAndAuth(t *testing.T) {
	echoAddr := echo(t)
	cfg, pin := selfSigned(t)
	addr := startRelay(t, &cfg, "u1", "p1")

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	tc := tls.Client(conn, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
		sum := sha256.Sum256(raw[0])
		if hex.EncodeToString(sum[:]) != pin {
			t.Fatalf("pin mismatch")
		}
		return nil
	}})
	if err := tc.Handshake(); err != nil {
		t.Fatal(err)
	}
	_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
	socksConnect(t, tc, "u1", "p1", echoAddr)
	if _, err := tc.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(tc, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo: %v %q", err, buf)
	}
	_ = tc.Close()

	// wrong password: the relay answers 01 01 (auth failed) and closes
	conn2, _ := net.Dial("tcp", addr)
	tc2 := tls.Client(conn2, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	if err := tc2.Handshake(); err != nil {
		t.Fatal(err)
	}
	_ = tc2.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := tc2.Write([]byte{5, 1, 2}); err != nil {
		t.Fatal(err)
	}
	r2 := bufio.NewReader(tc2)
	rep := make([]byte, 2)
	if _, err := io.ReadFull(r2, rep); err != nil || rep[1] != 0x02 {
		t.Fatalf("greeting: %v %x", err, rep)
	}
	if _, err := tc2.Write([]byte{1, 2, 'u', '1', 5, 'w', 'r', 'o', 'n', 'g'}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(r2, rep); err != nil || rep[0] != 1 || rep[1] != 1 {
		t.Fatalf("wrong password must be rejected with 01 01, got %x (%v)", rep, err)
	}
}

func TestRelayPlainNoAuth(t *testing.T) {
	echoAddr := echo(t)
	addr := startRelay(t, nil, "", "")
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	socksConnect(t, conn, "", "", echoAddr)
	if _, err := conn.Write([]byte("plain")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "plain" {
		t.Fatalf("echo: %v %q", err, buf)
	}
}
