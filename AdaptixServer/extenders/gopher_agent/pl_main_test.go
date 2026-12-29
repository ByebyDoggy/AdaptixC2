package main

import (
	"encoding/hex"
	"encoding/json"
	"testing"

	adaptix "github.com/Adaptix-Framework/axc2"
	"github.com/vmihailenco/msgpack/v5"
)

// decodeProfileString turns the "\xNN\xNN..." profile string into raw bytes.
func decodeProfileString(s string) []byte {
	raw := make([]byte, 0, len(s)/4)
	for i := 0; i+3 < len(s); i++ {
		if s[i] != '\\' || s[i+1] != 'x' {
			continue
		}
		b, err := hex.DecodeString(s[i+2 : i+4])
		if err != nil {
			continue
		}
		raw = append(raw, b[0])
		i += 3
	}
	return raw
}

func TestGenerateProfilesTorFromListener(t *testing.T) {
	AgentWatermark = "904e5493"
	listener := map[string]any{"protocol": "tcp", "encrypt_key": "00112233445566778899aabbccddeeff",
		"callback_addresses": "abc.onion:4444", "tcp_banner": "", "ssl": false, "tor": true}
	agent := map[string]any{"os": "linux", "arch": "amd64", "reconn_timeout": "5s", "reconn_count": 10}
	lp, _ := json.Marshal(listener)
	ac, _ := json.Marshal(agent)
	profiles, err := (&PluginAgent{}).GenerateProfiles(adaptix.BuildProfile{AgentConfig: string(ac),
		ListenerProfiles: []adaptix.TransportProfile{{Watermark: AgentWatermark, Profile: lp}}})
	if err != nil || len(profiles) != 1 {
		t.Fatalf("GenerateProfiles: %v (%d profiles)", err, len(profiles))
	}
	raw := decodeProfileString(string(profiles[0]))
	if len(raw) <= 16 {
		t.Fatalf("profile too short: %d bytes", len(raw))
	}
	dec, err := (&ExtenderAgent{}).Decrypt(raw[16:], raw[:16])
	if err != nil {
		t.Fatal(err)
	}
	var p Profile
	if err := msgpack.Unmarshal(dec, &p); err != nil {
		t.Fatal(err)
	}
	if !p.TorEnabled || p.TorSocksHost != "127.0.0.1" || p.TorSocksPort != 9050 {
		t.Fatalf("tor fields not derived from listener: %+v", p)
	}
	if len(p.Addresses) != 1 || p.Addresses[0] != "abc.onion:4444" {
		t.Fatalf("addresses = %v", p.Addresses)
	}
}

func TestGenerateProfilesTorDefaultsWhenDisabled(t *testing.T) {
	AgentWatermark = "904e5493"
	listener := map[string]any{"protocol": "tcp", "encrypt_key": "00112233445566778899aabbccddeeff",
		"callback_addresses": "10.0.0.1:4444", "tcp_banner": "", "ssl": false}
	agent := map[string]any{"os": "linux", "arch": "amd64", "reconn_timeout": "5s", "reconn_count": 10,
		"tor_socks_port": 9150} // explicit port without enabling: must stay disabled but keep the configured port
	lp, _ := json.Marshal(listener)
	ac, _ := json.Marshal(agent)
	profiles, err := (&PluginAgent{}).GenerateProfiles(adaptix.BuildProfile{AgentConfig: string(ac),
		ListenerProfiles: []adaptix.TransportProfile{{Watermark: AgentWatermark, Profile: lp}}})
	if err != nil || len(profiles) != 1 {
		t.Fatalf("GenerateProfiles: %v", err)
	}
	raw := decodeProfileString(string(profiles[0]))
	dec, err := (&ExtenderAgent{}).Decrypt(raw[16:], raw[:16])
	if err != nil {
		t.Fatal(err)
	}
	var p Profile
	if err := msgpack.Unmarshal(dec, &p); err != nil {
		t.Fatal(err)
	}
	if p.TorEnabled || p.TorSocksPort != 9150 {
		t.Fatalf("tor defaults wrong: %+v", p)
	}
}

func TestGenerateProfilesTorEmbeddedFlag(t *testing.T) {
	AgentWatermark = "904e5493"
	listener := map[string]any{"protocol": "tcp", "encrypt_key": "00112233445566778899aabbccddeeff",
		"callback_addresses": "abc.onion:4444", "tcp_banner": "", "ssl": false, "tor": true}
	agent := map[string]any{"os": "linux", "arch": "amd64", "reconn_timeout": "5s", "reconn_count": 10, "tor_embedded": true}
	lp, _ := json.Marshal(listener)
	ac, _ := json.Marshal(agent)
	profiles, err := (&PluginAgent{}).GenerateProfiles(adaptix.BuildProfile{AgentConfig: string(ac),
		ListenerProfiles: []adaptix.TransportProfile{{Watermark: AgentWatermark, Profile: lp}}})
	if err != nil || len(profiles) != 1 {
		t.Fatalf("GenerateProfiles: %v", err)
	}
	raw := decodeProfileString(string(profiles[0]))
	dec, err := (&ExtenderAgent{}).Decrypt(raw[16:], raw[:16])
	if err != nil {
		t.Fatal(err)
	}
	var p Profile
	if err := msgpack.Unmarshal(dec, &p); err != nil {
		t.Fatal(err)
	}
	if !p.TorEmbedded || !p.TorEnabled {
		t.Fatalf("tor_embedded must reach the profile: %+v", p)
	}
}
