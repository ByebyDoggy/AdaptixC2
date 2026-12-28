package main

import (
	"errors"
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
	switch conf.TorMode {
	case "managed":
		tp, err := torutil.Start(conf.TorBinary, filepath.Join(ListenerDataDir, "tor-"+name), 0, conf.PortBind, conf.PortBind, torWait)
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
	return nil
}

// stopTor stops the tor process owned by the named listener (no-op when there is none).
func stopTor(name string) {
	torMu.Lock()
	tp := torProcs[name]
	delete(torProcs, name)
	torMu.Unlock()
	_ = tp.Stop()
}
