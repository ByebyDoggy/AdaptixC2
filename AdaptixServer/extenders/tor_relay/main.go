// Command torrelay is AdaptixC2's relay for gophers with the embedded Tor client: a SOCKS5
// server (CONNECT only, optional user/password) wrapped in TLS 1.3, so a payload behind the
// GFW makes one ordinary-looking HTTPS connection to this host and speaks Tor through it.
// The relay never holds Tor keys and never learns the onion address.
//
//	torrelay -listen 0.0.0.0:1080 -user axrelay -passfile /root/torrelay.pass \
//	         -cert /etc/torrelay/relay.crt -key /etc/torrelay/relay.key          # self-signed (pin it)
//	torrelay -listen 0.0.0.0:1080 -user axrelay -passfile /root/torrelay.pass \
//	         -acme relay.example.com -acme-cache /var/lib/torrelay/acme           // Let's Encrypt
//	torrelay -listen 127.0.0.1:1080                                             // plain SOCKS5 (no TLS)
package main

import (
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/acme/autocert"
)

var (
	listen     = flag.String("listen", "0.0.0.0:1080", "host:port to listen on")
	user       = flag.String("user", "", "SOCKS5 username (empty = no authentication)")
	passfile   = flag.String("passfile", "", "file holding the SOCKS5 password")
	certFile   = flag.String("cert", "", "TLS certificate (PEM); enables TLS; omit for plain SOCKS5 or with -acme")
	keyFile    = flag.String("key", "", "TLS private key (PEM)")
	acmeDomain = flag.String("acme", "", "comma-separated domain names: serve TLS with a Let's Encrypt certificate (needs ports 80/443 reachable)")
	acmeCache  = flag.String("acme-cache", "/var/lib/torrelay/acme", "autocert cache directory")
	acmeEmail  = flag.String("acme-email", "", "optional ACME registration email")
	idle       = flag.Duration("idle-timeout", 10*time.Minute, "close tunnels idle for this long")
	logDest    = flag.Bool("log-destinations", false, "log every CONNECT destination (off by default)")
)

func main() {
	flag.Parse()
	password := ""
	if *passfile != "" {
		b, err := os.ReadFile(*passfile)
		if err != nil {
			log.Fatalf("passfile: %v", err)
		}
		password = strings.TrimSpace(string(b))
	}
	if *user != "" && password == "" {
		log.Fatalf("-user requires -passfile")
	}

	var tlsConfig *tls.Config
	switch {
	case *acmeDomain != "":
		m := &autocert.Manager{
			Cache:      autocert.DirCache(*acmeCache),
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(strings.Split(*acmeDomain, ",")...),
			Email:      *acmeEmail,
		}
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{"http/1.1", "acme-tls/1"}, GetCertificate: m.GetCertificate}
		go func() {
			log.Printf("acme http-01 challenge server on :80")
			log.Fatalf("acme challenge server: %v", httpServer(m.HTTPHandler(nil)))
		}()
	case *certFile != "" || *keyFile != "":
		cert, err := tls.LoadX509KeyPair(*certFile, *keyFile)
		if err != nil {
			log.Fatalf("cert: %v", err)
		}
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{"http/1.1"}, Certificates: []tls.Certificate{cert}}
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	if tlsConfig != nil {
		ln = tls.NewListener(ln, tlsConfig)
		log.Printf("torrelay listening on %s (SOCKS5 over TLS 1.3, user=%q)", *listen, *user)
	} else {
		log.Printf("torrelay listening on %s (plain SOCKS5, user=%q)", *listen, *user)
	}

	var active int64
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Printf("accept: %v", err)
			continue
		}
		go func() {
			n := atomic.AddInt64(&active, 1)
			defer atomic.AddInt64(&active, -1)
			if n > 2000 {
				c.Close()
				return
			}
			serve(c, *user, password)
		}()
	}
}

// serve runs one SOCKS5 session: greeting, optional user/pass auth, CONNECT, then a
// bidirectional copy with an idle timeout.
func serve(c net.Conn, user, password string) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))

	// greeting
	h := make([]byte, 2)
	if _, err := io.ReadFull(c, h); err != nil || h[0] != 0x05 {
		return
	}
	methods := make([]byte, int(h[1]))
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	method := byte(0xff)
	if user == "" {
		if contains(methods, 0x00) {
			method = 0x00
		}
	} else if contains(methods, 0x02) {
		method = 0x02
	}
	if _, err := c.Write([]byte{0x05, method}); err != nil || method == 0xff {
		return
	}
	if method == 0x02 {
		ver := make([]byte, 1)
		if _, err := io.ReadFull(c, ver); err != nil || ver[0] != 0x01 {
			return
		}
		ul := make([]byte, 1)
		if _, err := io.ReadFull(c, ul); err != nil {
			return
		}
		name := make([]byte, int(ul[0]))
		if _, err := io.ReadFull(c, name); err != nil {
			return
		}
		pl := make([]byte, 1)
		if _, err := io.ReadFull(c, pl); err != nil {
			return
		}
		pass := make([]byte, int(pl[0]))
		if _, err := io.ReadFull(c, pass); err != nil {
			return
		}
		if string(name) != user || string(pass) != password {
			_, _ = c.Write([]byte{0x01, 0x01})
			log.Printf("auth failed from %s", c.RemoteAddr())
			return
		}
		if _, err := c.Write([]byte{0x01, 0x00}); err != nil {
			return
		}
	}

	// request
	req := make([]byte, 4)
	if _, err := io.ReadFull(c, req); err != nil || req[0] != 0x05 || req[1] != 0x01 {
		if err == nil {
			_, _ = c.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		}
		return
	}
	var host string
	switch req[3] {
	case 0x01:
		b := make([]byte, 4)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = net.IP(b).String()
	case 0x04:
		b := make([]byte, 16)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = net.IP(b).String()
	case 0x03:
		l := make([]byte, 1)
		if _, err := io.ReadFull(c, l); err != nil {
			return
		}
		b := make([]byte, int(l[0]))
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = string(b)
	default:
		_, _ = c.Write([]byte{0x05, 0x08, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	pb := make([]byte, 2)
	if _, err := io.ReadFull(c, pb); err != nil {
		return
	}
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", int(pb[0])<<8|int(pb[1])))
	if *logDest {
		log.Printf("connect %s -> %s", c.RemoteAddr(), addr)
	}
	upstream, err := net.DialTimeout("tcp", addr, 20*time.Second)
	if err != nil {
		_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer upstream.Close()
	if _, err := c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	_ = c.SetDeadline(time.Time{})

	errc := make(chan error, 2)
	go func() {
		buf := make([]byte, 32*1024)
		for {
			_ = upstream.SetReadDeadline(time.Now().Add(*idle))
			n, err := upstream.Read(buf)
			if n > 0 {
				_ = c.SetWriteDeadline(time.Now().Add(*idle))
				if _, werr := c.Write(buf[:n]); werr != nil {
					errc <- werr
					return
				}
			}
			if err != nil {
				errc <- err
				return
			}
		}
	}()
	go func() {
		buf := make([]byte, 32*1024)
		for {
			_ = c.SetReadDeadline(time.Now().Add(*idle))
			n, err := c.Read(buf)
			if n > 0 {
				_ = upstream.SetWriteDeadline(time.Now().Add(*idle))
				if _, werr := upstream.Write(buf[:n]); werr != nil {
					errc <- werr
					return
				}
			}
			if err != nil {
				errc <- err
				return
			}
		}
	}()
	<-errc
}

func contains(b []byte, v byte) bool {
	for _, x := range b {
		if x == v {
			return true
		}
	}
	return false
}
