package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/ByebeDoggy/adaptix-torutil"
)

// torWait is how long applyTor blocks for tor to publish the hidden-service hostname.
var torWait = 60 * time.Second

var (
	torMu    sync.Mutex
	torProcs = map[string]*torutil.Process{}
)

// applyTor rewrites conf for Tor mode: loopback-only bind and "<onion>:<port_bind>" as the
// callback address list. tor_mode=managed starts (and registers) a tor process owned by this
// listener; tor_mode=external validates the operator-provided onion. Other values: no-op.
func applyTor(name string, conf *HTTPConfig) error {
	// Reusable default: the server-side tor proxy comes from the global config unless set here.
	if conf.TorProxy == "" {
		conf.TorProxy = torutil.ProxyFromGlobals(ListenerDataDir)
	}

	switch conf.TorMode {
	case "managed":
		if !torutil.ValidProxy(conf.TorProxy) {
			return errors.New("tor_proxy must be host:port")
		}
		tp, err := torutil.StartWithProxy(conf.TorBinary, filepath.Join(ListenerDataDir, "tor-"+name), 0, conf.PortBind, conf.PortBind, conf.TorProxy, torWait)
		if err != nil {
			return err
		}
		torMu.Lock()
		old := torProcs[name]
		torProcs[name] = tp
		torMu.Unlock()
		if old != nil {
			_ = old.Stop()
		}
		conf.OnionHost = tp.Onion()
	case "external":
		if !torutil.IsOnion(conf.OnionHost) {
			return errors.New("tor_mode=external requires onion_host (56-character v3 .onion)")
		}
	default:
		return nil
	}
	conf.Tor = true
	conf.HostBind = "127.0.0.1"
	conf.Addresses = torutil.OnionAddress(conf.OnionHost, conf.PortBind)
	// The beacon connects to the hosts listed in the malleable profile and Start() derives
	// Addresses from them, so the profile itself must point at the onion.
	if conf.ProfileContent != "" {
		rewritten, err := rewriteProfileHosts(conf.ProfileContent, conf.Addresses)
		if err != nil {
			return fmt.Errorf("tor_mode: malleable profile: %w", err)
		}
		conf.ProfileContent = rewritten
	}
	return nil
}

// rewriteProfileHosts base64-decodes a Kharon malleable profile and replaces every
// callback's "hosts" list with the given address (idempotent).
func rewriteProfileHosts(profileB64 string, address string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(profileB64)
	if err != nil {
		return "", fmt.Errorf("uploaded_file must be base64: %w", err)
	}
	var profile map[string]json.RawMessage
	if err := json.Unmarshal(raw, &profile); err != nil {
		return "", err
	}
	var callbacks []map[string]json.RawMessage
	if err := json.Unmarshal(profile["callbacks"], &callbacks); err != nil {
		return "", fmt.Errorf("callbacks missing: %w", err)
	}
	hosts, _ := json.Marshal([]string{address})
	for _, cb := range callbacks {
		cb["hosts"] = hosts
	}
	profile["callbacks"], _ = json.Marshal(callbacks)
	out, err := json.Marshal(profile)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(out), nil
}

// stopTor stops the tor process owned by the named listener (no-op when there is none).
func stopTor(name string) {
	torMu.Lock()
	tp := torProcs[name]
	delete(torProcs, name)
	torMu.Unlock()
	_ = tp.Stop()
}
