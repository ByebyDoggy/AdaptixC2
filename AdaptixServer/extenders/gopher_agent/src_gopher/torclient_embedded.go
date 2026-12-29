//go:build embedded_tor

package main

// In-process Tor client ("embedded tor" transport) built on github.com/ByebyDoggy/tor-go (MIT).
// Adapted from tor-go's socks/example_test.go: entry guards with a persistent state
// directory, link pinning, consensus signature/freshness validation, a circuit pool and a
// loopback SOCKS5 server. The gopher's existing SOCKS5 dialer sends .onion callbacks (and
// everything else when tor_enabled is set) through this server, so the target needs no tor
// process, service or extra binary. Build with -tags embedded_tor (see gopher_agent builder).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"sync"
	"time"

	"github.com/ByebyDoggy/tor-go/circpool"
	"github.com/ByebyDoggy/tor-go/circuit"
	"github.com/ByebyDoggy/tor-go/descriptor"
	"github.com/ByebyDoggy/tor-go/directory"
	"github.com/ByebyDoggy/tor-go/link"
	"github.com/ByebyDoggy/tor-go/onion"
	"github.com/ByebyDoggy/tor-go/pathselect"
	"github.com/ByebyDoggy/tor-go/socks"
)

const (
	embeddedTorConsensusRefresh = 2 * time.Hour // the consensus is valid for about three hours
	embeddedTorStatePrefix      = ".cache-"
)

var (
	embeddedTorMu   sync.Mutex
	embeddedTorAddr string
	embeddedTorStop func()
	embeddedTorErr  error
	embeddedTorDone bool
)

// startEmbeddedTor brings the in-process Tor client up once and returns its SOCKS5 address
// ("127.0.0.1:<port>"). Later calls return the same result. (A variable so tests can inject.)
var startEmbeddedTor = func() (string, error) {
	embeddedTorMu.Lock()
	defer embeddedTorMu.Unlock()
	if embeddedTorDone {
		return embeddedTorAddr, embeddedTorErr
	}
	embeddedTorDone = true
	embeddedTorAddr, embeddedTorStop, embeddedTorErr = runEmbeddedTor()
	return embeddedTorAddr, embeddedTorErr
}

func runEmbeddedTor() (string, func(), error) {
	state, err := os.MkdirTemp("", embeddedTorStatePrefix)
	if err != nil {
		return "", nil, err
	}
	_ = os.Chmod(state, 0o700)

	dial := embeddedTorDialPinned(embeddedTorDialProxy, embeddedTorDialPin)
	directory.DialTCP = dial

	cache := &directory.Cache{Dir: state}
	consensus, err := loadEmbeddedConsensus(cache)
	if err != nil {
		return "", nil, fmt.Errorf("embedded tor: consensus: %w", err)
	}

	builder := newEmbeddedCircuitBuilder(consensus)
	builder.guards.Dir = state
	builder.links.Dial = dial
	builder.links.OnSilent = func(relay link.Relay, opened time.Time) { builder.guards.Silent(relay.Identity, relay.Addr, opened) }
	builder.links.SetParams(consensus.Params)

	pool := circpool.NewPool(builder, circpool.PoolConfig{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		pool.Close()
		return "", nil, err
	}
	// .onion callbacks go through the onion client (introduction/rendezvous), everything
	// else through ordinary exit circuits; both share the guard set and the link pool.
	onions := onion.NewClient(builder, builder.getConsensus, nil)
	proxy := &socks.Server{
		Assigner: circpool.NewAssigner(pool),
		OnionDialContext: func(ctx context.Context, req circpool.Request) (io.ReadWriteCloser, error) {
			return onions.ConnectContext(ctx, req.Host, req.Port, req.Isolation)
		},
	}
	go func() { _ = proxy.Serve(ln) }()

	stopOnce := sync.Once{}
	stop := func() {
		stopOnce.Do(func() {
			_ = proxy.Close()
			_ = ln.Close()
			onions.Close()
			pool.Close()
		})
	}

	// Keep the consensus fresh for long-running agents.
	go func() {
		ticker := time.NewTicker(embeddedTorConsensusRefresh)
		defer ticker.Stop()
		for range ticker.C {
			if fresh, err := loadEmbeddedConsensus(cache); err == nil {
				builder.setConsensus(fresh)
			}
		}
	}()

	return ln.Addr().String(), stop, nil
}

// loadEmbeddedConsensus returns the relay list from the cache, or else bootstraps it from a
// directory authority (signature and freshness are always verified).
func loadEmbeddedConsensus(cache *directory.Cache) (*directory.Consensus, error) {
	text, _ := cache.LoadConsensus()
	certs, _ := cache.LoadKeyCerts()
	if consensus, err := checkEmbeddedConsensus(text, certs); err == nil {
		cache.LoadMicrodescriptors(consensus.Relays)
		if directory.PathFraction(consensus) >= consensus.MinPathFraction() {
			return consensus, nil
		}
	}

	authority := directory.DirAuthorities[rand.N(len(directory.DirAuthorities))]
	circ, l, err := directory.BootstrapCircuit(&authority, false, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _, _ = circ.Destroy(), l.Close() }()

	if text, err = directory.FetchConsensus(circ); err != nil {
		return nil, err
	}
	if certs, err = directory.FetchKeyCerts(circ); err != nil {
		return nil, err
	}
	consensus, err := checkEmbeddedConsensus(text, certs)
	if err != nil {
		return nil, err
	}
	if err := directory.UpdateRelaysWithMicrodescriptors(circ, consensus.Relays); err != nil {
		return nil, err
	}
	if directory.PathFraction(consensus) < consensus.MinPathFraction() {
		return nil, errors.New("the authority left out too many relays")
	}
	return consensus, errors.Join(
		cache.SaveConsensus(text, consensus.FreshUntil, consensus.ValidUntil),
		cache.SaveKeyCerts(certs),
		cache.SaveMicrodescriptors(consensus.Relays),
	)
}

func checkEmbeddedConsensus(text string, certs []directory.KeyCert) (*directory.Consensus, error) {
	if err := directory.ValidateSignatures(text, certs); err != nil {
		return nil, err
	}
	consensus, err := directory.ParseConsensus(text)
	if err != nil {
		return nil, err
	}
	return consensus, directory.ValidateFreshness(consensus)
}

// embeddedCircuitBuilder builds guard -> middle -> exit circuits, with guard identity
// pinning through link.Links and a swappable consensus.
type embeddedCircuitBuilder struct {
	mu        sync.RWMutex
	consensus *directory.Consensus
	guards    pathselect.Guards
	vanguards pathselect.Vanguards
	links     link.Links
}

func newEmbeddedCircuitBuilder(consensus *directory.Consensus) *embeddedCircuitBuilder {
	return &embeddedCircuitBuilder{consensus: consensus}
}

func (b *embeddedCircuitBuilder) setConsensus(c *directory.Consensus) {
	b.mu.Lock()
	b.consensus = c
	b.mu.Unlock()
}

func (b *embeddedCircuitBuilder) getConsensus() *directory.Consensus {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.consensus
}

func (b *embeddedCircuitBuilder) Build() (*circuit.Circuit, io.Closer, error) {
	consensus := b.getConsensus()
	guard, err := b.guards.Select(consensus, nil)
	if err != nil {
		return nil, nil, err
	}
	exit, err := pathselect.SelectExit(consensus, guard.Relay)
	if err != nil {
		return nil, nil, err
	}
	middle, err := pathselect.SelectMiddle(consensus, guard.Relay, exit)
	if err != nil {
		return nil, nil, err
	}
	circ, share, err := b.connect(guard)
	if err != nil {
		return nil, nil, err
	}
	closer := embeddedCloser(func() error {
		defer share.Release()
		return circ.Destroy()
	})
	if !b.guards.Succeeded(guard) {
		return nil, nil, errors.Join(errors.New("a better guard may work again"), closer.Close())
	}
	circ.ExtendByEd25519ID = consensus.ExtendByEd25519ID()
	circ.ExitAllowsIPv6 = exit.AllowsIPv6Port
	for _, relay := range []*directory.Relay{middle, exit} {
		if err := circ.Extend(embeddedRelayInfo(relay), nil); err != nil {
			return nil, nil, errors.Join(err, closer.Close())
		}
	}
	circ.StartReadLoop()
	return circ, closer, nil
}

// connect creates a circuit to the guard and reports the guard if it fails.
func (b *embeddedCircuitBuilder) connect(guard *pathselect.FirstHop) (*circuit.Circuit, *link.Share, error) {
	began := time.Now()
	share, err := b.links.Get(link.Relay{
		Addr:      guard.Addr.String(),
		Identity:  guard.Identity,
		Ed25519ID: guard.Ed25519ID,
	}, nil)
	if err != nil {
		b.guards.Failed(guard, began)
		return nil, nil, err
	}
	circ, err := circuit.Create(share.Link, embeddedRelayInfo(guard.Relay), nil)
	if err != nil {
		if share.CreateFailed() {
			b.guards.Failed(guard, began)
		}
		share.Release()
		return nil, nil, err
	}
	share.Created()
	return circ, share, nil
}

func embeddedRelayInfo(relay *directory.Relay) *descriptor.RelayInfo {
	return &descriptor.RelayInfo{
		NodeID:       relay.Identity,
		NtorOnionKey: relay.NtorOnionKey,
		Address:      relay.Address,
		ORPort:       relay.ORPort,
		Ed25519ID:    relay.Ed25519ID,
	}
}

// BuildCircuit implements onion.CircuitBuilder the way tor-go's cmd/tor-client does: guard,
// then the second and third relays from pathselect.Vanguards (the third is the rendezvous
// point, or the relay before target), then target itself when there is one. The read loop
// stays off: the onion client reads the introduction/rendezvous setup itself.
func (b *embeddedCircuitBuilder) BuildCircuit(target *descriptor.RelayInfo) (*onion.BuiltCircuit, error) {
	consensus := b.getConsensus()
	guard, err := b.guards.Select(consensus, nil)
	if err != nil {
		return nil, err
	}
	var targetID *[20]byte
	if target != nil {
		id := target.NodeID
		targetID = &id
	}
	second, third, err := b.vanguards.Select(consensus, guard.Identity, targetID)
	if err != nil {
		return nil, err
	}
	circ, share, err := b.connect(guard)
	if err != nil {
		return nil, err
	}
	closer := embeddedCloser(func() error {
		defer share.Release()
		return circ.Destroy()
	})
	if !b.guards.Succeeded(guard) {
		return nil, errors.Join(errors.New("a guard that was used before may work again"), closer.Close())
	}
	circ.ExtendByEd25519ID = consensus.ExtendByEd25519ID()
	built := &onion.BuiltCircuit{Circuit: circ, LinkCloser: closer}
	hops := []*descriptor.RelayInfo{embeddedRelayInfo(second), embeddedRelayInfo(third)}
	if target != nil {
		hops = append(hops, target)
	}
	for _, hop := range hops {
		if err := circ.Extend(hop, nil); err != nil {
			return nil, errors.Join(err, closer.Close())
		}
		built.LastHop = hop
		built.Path = append(built.Path, hop.NodeID)
	}
	return built, nil
}

type embeddedCloser func() error

func (f embeddedCloser) Close() error { return f() }
