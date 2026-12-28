package main

import (
	"strings"
	"testing"
)

func TestApplyTorExternal(t *testing.T) {
	conf := HTTPConfig{HostBind: "0.0.0.0", PortBind: 8080, Addresses: "placeholder:8080", TorMode: "external",
		OnionHost: "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion"}
	if err := applyTor("x", &conf); err != nil {
		t.Fatal(err)
	}
	if conf.HostBind != "127.0.0.1" || !conf.Tor || conf.Addresses != "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion:8080" {
		t.Fatalf("conf = %+v", conf)
	}
	if err := applyTor("x", &HTTPConfig{TorMode: "external", OnionHost: "nope"}); err == nil {
		t.Fatal("expected invalid onion error")
	}
}

func TestApplyTorManagedMissingBinary(t *testing.T) {
	old := ListenerDataDir
	ListenerDataDir = t.TempDir()
	t.Cleanup(func() { ListenerDataDir = old })
	err := applyTor("m", &HTTPConfig{HostBind: "0.0.0.0", PortBind: 8080, TorMode: "managed", TorBinary: "/nonexistent/tor"})
	if err == nil || !strings.Contains(err.Error(), "torutil") {
		t.Fatalf("expected torutil start failure, got %v", err)
	}
}

func TestApplyTorDisabled(t *testing.T) {
	conf := HTTPConfig{HostBind: "0.0.0.0", PortBind: 8080, Addresses: "c2.example.com:8080"}
	if err := applyTor("x", &conf); err != nil {
		t.Fatal(err)
	}
	if conf.Tor || conf.HostBind != "0.0.0.0" || conf.Addresses != "c2.example.com:8080" {
		t.Fatalf("plain listener must stay untouched: %+v", conf)
	}
}
