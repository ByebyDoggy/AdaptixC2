//go:build embedded_tor

package main

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// echoServer accepts one connection and echoes bytes.
func echoServer(t *testing.T) string {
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
			go func(c net.Conn) { _, _ = io.Copy(c, c); _ = c.Close() }(c)
		}
	}()
	return ln.Addr().String()
}

// socks5Proxy is a minimal SOCKS5 server (no auth or user/pass) forwarding to the requested addr.
func socks5Proxy(t *testing.T, user, pass string) string {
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
			go serveSocksConn(c, user)
		}
	}()
	return ln.Addr().String()
}

func serveSocksConn(c net.Conn, user string) {
	defer c.Close()
	{
		br := bufio.NewReader(c)
		g := make([]byte, 2)
		if _, err := io.ReadFull(br, g); err != nil {
			return
		}
		if _, err := io.ReadFull(br, make([]byte, int(g[1]))); err != nil { // method list
			return
		}
		method := byte(0)
		if user != "" {
			method = 2
		}
		_, _ = c.Write([]byte{5, method})
		if method == 2 {
			l := make([]byte, 2)
			_, _ = io.ReadFull(br, l)
			creds := make([]byte, int(l[1]))
			_, _ = io.ReadFull(br, creds)
			pl := make([]byte, 1)
			_, _ = io.ReadFull(br, pl)
			_, _ = io.ReadFull(br, make([]byte, int(pl[0])))
			_, _ = c.Write([]byte{1, 0})
		}
		h := make([]byte, 4)
		if _, err := io.ReadFull(br, h); err != nil {
			return
		}
		if h[3] == 3 {
			l := make([]byte, 1)
			_, _ = io.ReadFull(br, l)
			h[3] = byte(l[0])
			_, _ = io.ReadFull(br, make([]byte, int(l[0])))
		} else {
			_, _ = io.ReadFull(br, make([]byte, map[byte]int{1: 4, 4: 16}[h[3]]))
		}
		_, _ = io.ReadFull(br, make([]byte, 2))
		up, err := net.Dial("tcp", echoAddr)
		if err != nil {
			_, _ = c.Write([]byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0})
			return
		}
		_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
		go func() { _, _ = io.Copy(up, br); _ = up.Close() }()
		_, _ = io.Copy(c, up)
	}
}

var echoAddr string

func httpConnectProxy(t *testing.T) string {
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
			go serveHTTPConn(c)
		}
	}()
	return ln.Addr().String()
}

func serveHTTPConn(c net.Conn) {
	defer c.Close()
	{
		br := bufio.NewReader(c)
		for {
			line, err := br.ReadString('\n')
			if err != nil || strings.TrimSpace(line) == "" {
				break
			}
		}
		up, err := net.Dial("tcp", echoAddr)
		if err != nil {
			_, _ = c.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
			return
		}
		_, _ = c.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() { _, _ = io.Copy(up, br); _ = up.Close() }()
		_, _ = io.Copy(c, up)
	}
}

func TestDialUpstreamProxy(t *testing.T) {
	echoAddr = echoServer(t)
	socksNoAuth := socks5Proxy(t, "", "")
	socksAuth := socks5Proxy(t, "u1", "p1")
	httpProxy := httpConnectProxy(t)

	cases := []struct {
		name  string
		proxy string
		want  string
	}{
		{"socks5 no auth", "socks5://" + socksNoAuth, "hello-socks"},
		{"socks5 with auth", "socks5://u1:p1@" + socksAuth, "hello-auth"},
		{"http connect", "http://" + httpProxy, "hello-http"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := dialUpstreamProxy(tc.proxy, echoAddr)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := conn.Write([]byte(tc.want)); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, len(tc.want))
			if _, err := io.ReadFull(conn, buf); err != nil {
				t.Fatalf("echo: %v", err)
			}
			if string(buf) != tc.want {
				t.Fatalf("got %q", buf)
			}
		})
	}

	if d := embeddedTorDial("  "); d != nil {
		t.Fatal("blank proxy must mean direct dialing")
	}
	if _, err := dialUpstreamProxy("ftp://127.0.0.1:1", echoAddr); err == nil {
		t.Fatal("unsupported scheme must fail")
	}
	if _, err := dialUpstreamProxy("socks5://127.0.0.1", echoAddr); err == nil {
		t.Fatal("proxy without port must fail")
	}
}
