//go:build !embedded_tor

package main

// Default build: no in-process Tor client. Payloads generated with "tor_embedded" are built
// with -tags embedded_tor (torclient_embedded.go); without the tag the gopher behaves exactly
// as before and relies on an external SOCKS5 proxy for .onion callbacks.

import "errors"

var startEmbeddedTor = func() (string, error) {
	return "", errors.New("embedded tor: this payload was built without -tags embedded_tor")
}

