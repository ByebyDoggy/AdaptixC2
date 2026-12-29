package torutil

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWriteTorrcProxy(t *testing.T) {
	dir := t.TempDir()
	p, err := WriteTorrc(dir, 19050, 8080, 8080, "127.0.0.1:7899")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	for _, want := range []string{"HTTPSProxy 127.0.0.1:7899", "SocksPort 127.0.0.1:19050"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("torrc missing %q:\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "HTTPSProxy  ") {
		t.Fatal("empty proxy must not be written")
	}
	if _, err := WriteTorrc(dir, 0, 80, 80, "bad proxy"); err == nil {
		t.Fatal("expected invalid proxy error")
	}
}

func TestWriteTorrc(t *testing.T) {
	dir := t.TempDir()
	p, err := WriteTorrc(dir, 0, 8080, 8080, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"HiddenServiceDir " + filepath.Join(dir, "hidden_service"),
		"HiddenServicePort 8080 127.0.0.1:8080",
		"DataDirectory " + filepath.Join(dir, "data"),
		"SocksPort 0", // socksPort 0 disables the SOCKS port (bare "0" is tor syntax for disabled)
	} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("torrc missing %q:\n%s", want, b)
		}
	}
	// different hidden/local ports (e.g. onion:80 -> loopback 4444)
	if _, err := WriteTorrc(t.TempDir(), 19050, 80, 4444, ""); err != nil {
		t.Fatal(err)
	}
}

func TestIsOnion(t *testing.T) {
	if !IsOnion("abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion") {
		t.Fatal("v3 onion rejected")
	}
	for _, bad := range []string{"abc.onion", "example.com", "", "x.onion:80", "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567ABCDEFGHIJKLMNOPQRSTUVWX.onion", "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion\n"} {
		if IsOnion(bad) {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestWaitOnion(t *testing.T) {
	dir := t.TempDir()
	hs := filepath.Join(dir, "hidden_service")
	if err := os.MkdirAll(hs, 0o700); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(hs, "hostname"), []byte("abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion\n"), 0o600)
	}()
	onion, err := WaitOnion(dir, 3*time.Second)
	if err != nil || !IsOnion(onion) {
		t.Fatalf("WaitOnion=%q err=%v", onion, err)
	}
	if _, err := WaitOnion(t.TempDir(), 200*time.Millisecond); err == nil {
		t.Fatal("expected timeout")
	}
}

func TestStartFakeBinary(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("posix shell stub")
	}
	dir := t.TempDir()
	stub := filepath.Join(dir, "fake-tor")
	script := "#!/bin/sh\nmkdir -p \"$(dirname \"$2\")\"/hidden_service\nprintf 'abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion\\n' > \"$(dirname \"$2\")\"/hidden_service/hostname\nexec sleep 600\n"
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := Start(stub, dir, 0, 8080, 8080, 5*time.Second)
	if p == nil {
		t.Fatal("nil process")
	}
	if _, err := StartWithProxy(stub, t.TempDir(), 0, 8080, 8080, "bad proxy", time.Second); err == nil {
		t.Fatal("expected invalid proxy error")
	}
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !IsOnion(p.Onion()) {
		t.Fatalf("onion %q", p.Onion())
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(); err != nil {
		t.Fatalf("second Stop must be a no-op: %v", err)
	}
	if _, err := Start("/nonexistent/tor", t.TempDir(), 0, 80, 80, time.Second); err == nil {
		t.Fatal("expected start failure for missing binary")
	}
}

func TestProxyFromGlobals(t *testing.T) {
	data := t.TempDir()
	ld := filepath.Join(data, "listener")
	_ = os.MkdirAll(ld, 0o755)
	if ProxyFromGlobals(ld) != "" {
		t.Fatal("missing file must give empty proxy")
	}
	_ = os.WriteFile(filepath.Join(data, GlobalConfigFileName), []byte(`{"tor_proxy":" 127.0.0.1:7899 ","rpc":"x"}`), 0o600)
	if ProxyFromGlobals(ld) != "127.0.0.1:7899" {
		t.Fatalf("got %q", ProxyFromGlobals(ld))
	}
	_ = os.WriteFile(filepath.Join(data, GlobalConfigFileName), []byte(`{"tor_proxy":"bad"}`), 0o600)
	if ProxyFromGlobals(ld) != "" {
		t.Fatal("invalid proxy must be ignored")
	}
}
