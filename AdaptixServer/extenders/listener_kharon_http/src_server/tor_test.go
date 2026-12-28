package main

import (
	"encoding/base64"
	"encoding/json"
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

func TestRewriteProfileHosts(t *testing.T) {
	profile := `{"callbacks":[{"hosts":["10.0.0.1:8080","10.0.0.2:8080"],"user_agent":"UA","server_error":{"http_status":404}}],"other":1}`
	b64 := base64.StdEncoding.EncodeToString([]byte(profile))
	out, err := rewriteProfileHosts(b64, "abc.onion:8080")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(out)
	var p map[string]json.RawMessage
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	var cbs []map[string]json.RawMessage
	_ = json.Unmarshal(p["callbacks"], &cbs)
	if string(cbs[0]["hosts"]) != `["abc.onion:8080"]` || string(cbs[0]["user_agent"]) != `"UA"` || string(p["other"]) != "1" {
		t.Fatalf("rewritten profile = %s", raw)
	}
	// idempotent
	again, _ := rewriteProfileHosts(out, "abc.onion:8080")
	if again != out {
		t.Fatal("rewrite must be idempotent")
	}
	if _, err := rewriteProfileHosts("not-base64!!", "x.onion:1"); err == nil {
		t.Fatal("expected base64 error")
	}
	if _, err := rewriteProfileHosts(base64.StdEncoding.EncodeToString([]byte(`{"a":1}`)), "x.onion:1"); err == nil {
		t.Fatal("expected callbacks error")
	}
}

func TestApplyTorExternalRewritesProfile(t *testing.T) {
	profile := base64.StdEncoding.EncodeToString([]byte(`{"callbacks":[{"hosts":["10.0.0.1:8080"]}]}`))
	conf := HTTPConfig{HostBind: "0.0.0.0", PortBind: 8080, ProfileContent: profile, TorMode: "external",
		OnionHost: "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion"}
	if err := applyTor("x", &conf); err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(conf.ProfileContent)
	if !strings.Contains(string(raw), "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion:8080") {
		t.Fatalf("profile not rewritten: %s", raw)
	}
}

func TestApplyTorRejectsBadProxy(t *testing.T) {
	err := applyTor("m", &HTTPConfig{HostBind: "0.0.0.0", PortBind: 4444, TorMode: "managed", TorProxy: "not a proxy"})
	if err == nil || !strings.Contains(err.Error(), "tor_proxy") {
		t.Fatalf("expected tor_proxy validation error, got %v", err)
	}
}
