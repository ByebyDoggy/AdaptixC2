package main

import (
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/ByebeDoggy/adaptix-torutil"
)

// torWait is how long applyTor blocks for tor to publish the hidden-service hostname
// (a fresh DataDirectory bootstraps the consensus first; normally 10-60s).
var torWait = 60 * time.Second

var (
	torMu    sync.Mutex
	torProcs = map[string]*torutil.Process{}
)

// applyTor rewrites conf for Tor mode: loopback-only bind and "<onion>:<port_bind>" as the
// callback. With tor_mode=managed it starts (and registers) a tor process owned by this
// listener; with tor_mode=external it validates the operator-provided onion. Any other
// tor_mode leaves conf untouched.
func applyTor(name string, conf *TransportConfig) error {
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
		// A listener re-created under the same name replaces its previous tor process.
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
	conf.Callback_addresses = torutil.OnionAddress(conf.OnionHost, conf.PortBind)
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
