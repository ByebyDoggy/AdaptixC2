package main

import (
	"strings"
	"testing"
)

func TestApplyTorExternal(t *testing.T) {
	conf := TransportConfig{HostBind: "0.0.0.0", PortBind: 4444, Callback_addresses: "placeholder:4444", TorMode: "external",
		OnionHost: "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion"}
	if err := applyTor("x", &conf); err != nil {
		t.Fatal(err)
	}
	if conf.HostBind != "127.0.0.1" || !conf.Tor || conf.Callback_addresses != "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion:4444" {
		t.Fatalf("conf = %+v", conf)
	}
	if err := applyTor("x", &TransportConfig{TorMode: "external", OnionHost: "nope"}); err == nil {
		t.Fatal("expected invalid onion error")
	}
}

func TestApplyTorManagedMissingBinary(t *testing.T) {
	dir := t.TempDir()
	old := ListenerDataDir
	ListenerDataDir = dir
	t.Cleanup(func() { ListenerDataDir = old })
	err := applyTor("m", &TransportConfig{HostBind: "0.0.0.0", PortBind: 4444, Callback_addresses: "placeholder:4444", TorMode: "managed", TorBinary: "/nonexistent/tor"})
	if err == nil || !strings.Contains(err.Error(), "torutil") {
		t.Fatalf("expected torutil start failure, got %v", err)
	}
}

func TestApplyTorDisabled(t *testing.T) {
	conf := TransportConfig{HostBind: "0.0.0.0", PortBind: 4444, Callback_addresses: "10.0.0.1:4444"}
	if err := applyTor("x", &conf); err != nil {
		t.Fatal(err)
	}
	if conf.Tor || conf.HostBind != "0.0.0.0" || conf.Callback_addresses != "10.0.0.1:4444" {
		t.Fatalf("plain listener must stay untouched: %+v", conf)
	}
}

func TestApplyTorRejectsBadProxy(t *testing.T) {
	err := applyTor("m", &TransportConfig{HostBind: "0.0.0.0", PortBind: 4444, TorMode: "managed", TorProxy: "not a proxy"})
	if err == nil || !strings.Contains(err.Error(), "tor_proxy") {
		t.Fatalf("expected tor_proxy validation error, got %v", err)
	}
}
