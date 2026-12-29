package main

import (
	"errors"
	"testing"

	"gopher/utils"
)

func TestConfigureEmbeddedTor(t *testing.T) {
	orig := startEmbeddedTor
	t.Cleanup(func() { startEmbeddedTor = orig })

	// not embedded: SOCKS settings untouched even if the client would start
	startEmbeddedTor = func() (string, error) { return "127.0.0.1:19050", nil }
	p := utils.Profile{TorSocksHost: "10.0.0.1", TorSocksPort: 1080}
	configureEmbeddedTor(&p)
	if p.TorSocksHost != "10.0.0.1" || p.TorSocksPort != 1080 {
		t.Fatalf("non-embedded profile must stay untouched: %+v", p)
	}

	// embedded: host/port come from the in-process client
	p = utils.Profile{TorEmbedded: true, TorSocksPort: 1080}
	configureEmbeddedTor(&p)
	if p.TorSocksHost != "127.0.0.1" || p.TorSocksPort != 19050 {
		t.Fatalf("embedded profile must use the client's address: %+v", p)
	}

	// client failed to start: keep whatever the profile had
	startEmbeddedTor = func() (string, error) { return "", errors.New("no network") }
	p = utils.Profile{TorEmbedded: true, TorSocksHost: "10.0.0.1", TorSocksPort: 1080}
	configureEmbeddedTor(&p)
	if p.TorSocksHost != "10.0.0.1" || p.TorSocksPort != 1080 {
		t.Fatalf("failed start must keep the profile settings: %+v", p)
	}
}

func TestConfigureEmbeddedTorSetsDialerBeforeStart(t *testing.T) {
	orig := startEmbeddedTor
	t.Cleanup(func() { startEmbeddedTor = orig })
	var seenProxy, seenPin string
	startEmbeddedTor = func() (string, error) {
		seenProxy, seenPin = embeddedTorDialProxy, embeddedTorDialPin // must already be set when the client starts
		return "127.0.0.1:19051", nil
	}
	configureEmbeddedTor(&utils.Profile{TorEmbedded: true, TorDialProxy: "socks5+tls://u:p@10.0.0.1:1080", TorDialPin: "ab"})
	if seenProxy != "socks5+tls://u:p@10.0.0.1:1080" || seenPin != "ab" {
		t.Fatalf("dialer not configured before start: proxy=%q pin=%q", seenProxy, seenPin)
	}
}
