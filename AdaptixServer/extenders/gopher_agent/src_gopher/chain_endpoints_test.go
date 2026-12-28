package main

import (
	"net"
	"reflect"
	"testing"
	"time"
)

// abiEncodeStringArray encodes a string[] return value (ABI: offset 0x20, length,
// per-element offsets relative to the word after the length, then padded data).
func abiEncodeStringArray(items []string) string {
	out := append(abiWord(32), abiWord(uint64(len(items)))...)
	cur := uint64(32 * len(items))
	for _, s := range items {
		out = append(out, abiWord(cur)...)
		cur += uint64(32 + ((len(s)+31)/32)*32)
	}
	for _, s := range items {
		b := []byte(s)
		padded := make([]byte, ((len(b)+31)/32)*32)
		copy(padded, b)
		out = append(out, abiWord(uint64(len(b)))...)
		out = append(out, padded...)
	}
	return "0x" + hexEncode(out)
}

func hexEncode(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, x := range b {
		out = append(out, digits[x>>4], digits[x&0xf])
	}
	return string(out)
}

func TestABIEncodeStringArrayRoundTrip(t *testing.T) {
	// cross-check against the layout produced by `cast abi-encode "f(string[])" '["abc.onion:80"]'`
	enc := abiEncodeStringArray([]string{"abc.onion:80"})
	dec, err := decodeABIStringArray(mustDecodeHex(t, enc))
	if err != nil || !reflect.DeepEqual(dec, []string{"abc.onion:80"}) {
		t.Fatalf("roundtrip = %v err=%v", dec, err)
	}
	// known layout (cast abi-encode "f(string[])" '["abc.onion:80"]')
	want := "0x" +
		"0000000000000000000000000000000000000000000000000000000000000020" +
		"0000000000000000000000000000000000000000000000000000000000000001" +
		"0000000000000000000000000000000000000000000000000000000000000020" +
		"000000000000000000000000000000000000000000000000000000000000000c" +
		"6162632e6f6e696f6e3a38300000000000000000000000000000000000000000"
	if enc != want {
		t.Fatalf("encoding mismatch:\n got %s\nwant %s", enc, want)
	}
}

func TestChainResolverAddressesFromEndpoints(t *testing.T) {
	m := &mockChain{domain: "abc.onion", enabled: true, chainID: "0x61"}
	m.setEndpoints([]string{"abc.onion:4444", "def.onion:4444"}, false)
	r := newTestResolver(t, m)
	r.refresh()

	embedded := []string{"10.0.0.1:4444", "10.0.0.2:4444"}
	if got := r.Addresses(embedded); !reflect.DeepEqual(got, []string{"abc.onion:4444", "def.onion:4444"}) {
		t.Fatalf("Addresses = %v", got)
	}
	// full addresses come from the chain: Rewrite must not touch them (nor embedded ws URLs)
	if got := r.Rewrite("wss://embedded.example.com/ws?k=1"); got != "wss://embedded.example.com/ws?k=1" {
		t.Fatalf("Rewrite with endpoints = %q", got)
	}
	// the returned slice is a copy
	got := r.Addresses(embedded)
	got[0] = "mutated"
	if again := r.Addresses(embedded); again[0] != "abc.onion:4444" {
		t.Fatal("Addresses must return a copy")
	}

	// owner clears the list -> fall back to embedded addresses
	m.setEndpoints(nil, false)
	r.refresh()
	if got := r.Addresses(embedded); !reflect.DeepEqual(got, embedded) {
		t.Fatalf("after clear Addresses = %v", got)
	}

	// disabled -> embedded even if endpoints exist
	m.setEndpoints([]string{"abc.onion:4444"}, false)
	m.set("abc.onion", false)
	r.refresh()
	if got := r.Addresses(embedded); !reflect.DeepEqual(got, embedded) {
		t.Fatalf("disabled Addresses = %v", got)
	}
}

func TestChainResolverEndpointsRPCErrorKeepsPrevious(t *testing.T) {
	m := &mockChain{domain: "abc.onion", enabled: true, chainID: "0x61"}
	m.setEndpoints([]string{"abc.onion:4444"}, false)
	r := newTestResolver(t, m)
	r.refresh()

	m.setEndpoints(nil, true) // v1 contract / RPC revert
	r.refresh()
	if got := r.Addresses([]string{"embedded:1"}); !reflect.DeepEqual(got, []string{"abc.onion:4444"}) {
		t.Fatalf("previous endpoints must be kept on endpoints() failure, got %v", got)
	}
	// a plain v1 contract (endpoints never worked) simply never sets endpoints
	m2 := &mockChain{domain: "abc.onion", enabled: true, chainID: "0x61"}
	m2.setEndpoints(nil, true)
	r2 := newTestResolver(t, m2)
	r2.refresh()
	if got := r2.Addresses([]string{"embedded:1"}); !reflect.DeepEqual(got, []string{"embedded:1"}) {
		t.Fatalf("v1 contract Addresses = %v", got)
	}
}

func TestChainResolverIgnoresInvalidEndpoints(t *testing.T) {
	m := &mockChain{domain: "abc.onion", enabled: true, chainID: "0x61"}
	m.setEndpoints([]string{"has space.onion:4444"}, false)
	r := newTestResolver(t, m)
	r.refresh()
	if got := r.Addresses([]string{"embedded:1"}); !reflect.DeepEqual(got, []string{"embedded:1"}) {
		t.Fatalf("invalid endpoints must be ignored, got %v", got)
	}
	if r.lastErr != "" {
		t.Fatalf("invalid endpoints must not disable the legacy override: %q", r.lastErr)
	}
}

func TestChainResolverEndpointsChangeClosesConn(t *testing.T) {
	m := &mockChain{domain: "abc.onion", enabled: true, chainID: "0x61"}
	m.setEndpoints([]string{"abc.onion:4444", "def.onion:4444"}, false)
	r := newTestResolver(t, m)
	r.refresh()

	c1, c2 := net.Pipe()
	defer c2.Close()
	// a connection to the second endpoint must be accepted (no host check when endpoints are active)
	if !r.SetActiveConn(c1, "def.onion:4444") {
		t.Fatal("expected connection to an on-chain endpoint to be registered")
	}

	m.setEndpoints([]string{"ghi.onion:4444"}, false)
	r.refresh()
	_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1)
	if _, err := c2.Read(buf); err == nil {
		t.Fatal("expected active connection to be closed when endpoints change")
	}
}

func TestDecodeABIStringArray(t *testing.T) {
	// cast abi-encode "f(string[])" '["abc.onion:80","https://c2.example.com:443"]'
	raw := mustDecodeHex(t, "0x0000000000000000000000000000000000000000000000000000000000000020000000000000000000000000000000000000000000000000000000000000000200000000000000000000000000000000000000000000000000000000000000400000000000000000000000000000000000000000000000000000000000000080000000000000000000000000000000000000000000000000000000000000000c6162632e6f6e696f6e3a38300000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000001a68747470733a2f2f63322e6578616d706c652e636f6d3a343433000000000000")
	got, err := decodeABIStringArray(raw)
	if err != nil || !reflect.DeepEqual(got, []string{"abc.onion:80", "https://c2.example.com:443"}) {
		t.Fatalf("decode = %v err=%v", got, err)
	}
	// 64 zero bytes is a valid empty array; a misaligned offset must be rejected
	misaligned := make([]byte, 64)
	misaligned[31] = 1
	for _, bad := range [][]byte{nil, make([]byte, 31), misaligned} {
		if _, err := decodeABIStringArray(bad); err == nil {
			t.Fatalf("accepted invalid data %v", bad)
		}
	}
}

func TestSelectorHexEndpoints(t *testing.T) {
	if got := selectorHex(chainSigEndpoints); got != "0x3e94325d" {
		t.Fatalf("endpoints selector = %s, want 0x3e94325d", got)
	}
}
