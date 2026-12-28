package main

import (
	"context"
	"errors"
	"net"
	"strings"
)

// dialJobConn opens the side connection that job-based commands (run, download,
// BOF, socks, terminal) use to stream results. It mirrors the main connect
// loop: resolve the callback through the chain-domain resolver first, then use
// the same transport the primary session used (wss:// or raw TCP/TLS).
//
// Without this, every job command dialed profile.Addresses[0] verbatim, which
// breaks whenever the callback is a WebSocket URL (domain-fronted listener):
// the dial went to "wss://..." as if it were host:port and failed with
// "lookup ...: unknown port".
func dialJobConn() (net.Conn, error) {
	if len(profile.Addresses) == 0 {
		return nil, errors.New("no callback address in profile")
	}

	addrs := profile.Addresses
	if activeResolver != nil {
		addrs = activeResolver.Addresses(addrs)
	}
	if len(addrs) == 0 {
		addrs = profile.Addresses
	}
	addr := addrs[0]
	if activeResolver != nil {
		addr = activeResolver.Rewrite(addr)
	}

	if strings.HasPrefix(addr, "wss://") || strings.HasPrefix(addr, "ws://") {
		return dialWebSocket(addr)
	}

	ctx := context.Background()
	if !profile.UseSSL {
		return dialTCP(ctx, addr)
	}
	return dialTLS(ctx, addr)
}
