package main

// Profile hook shared by both builds: the embedded client lives behind the startEmbeddedTor
// variable (real implementation with -tags embedded_tor, a stub otherwise).

import (
	"net"

	"gopher/utils"
)

// configureEmbeddedTor points the profile's SOCKS5 settings at the embedded client.
func configureEmbeddedTor(p *utils.Profile) {
	if p == nil || !p.TorEmbedded {
		return
	}
	// The upstream proxy/pin must be in place before the client starts (it is started once).
	embeddedTorDialProxy = p.TorDialProxy
	embeddedTorDialPin = p.TorDialPin
	addr, err := startEmbeddedTor()
	if err != nil {
		return
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return
	}
	port := 0
	for _, c := range []byte(portStr) {
		if c < '0' || c > '9' {
			return
		}
		port = port*10 + int(c-'0')
	}
	p.TorSocksHost, p.TorSocksPort = host, port
}

// embeddedTorDialProxy is the upstream proxy for the embedded client (set before it starts).
var embeddedTorDialProxy string

// embeddedTorDialPin is the SHA-256 (hex) of the TLS relay certificate.
var embeddedTorDialPin string
