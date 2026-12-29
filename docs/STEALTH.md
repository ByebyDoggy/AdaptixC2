# Stealth transports: Tor hidden services, on-chain endpoint redundancy, Kharon

This document describes the three transport-hardening features added to this fork and how
to use them from the teamserver, the agent builders and the MCP server.

## 1. Tor hidden services (`tor_mode` on existing listeners)

No new listener type: every supported listener (`GopherTCP`, `KharonHTTP`) can be exposed
as a Tor v3 hidden service through three config fields:

| field | meaning |
|---|---|
| `tor_mode` | `managed` (the teamserver launches tor and owns the process) or `external` (reuse an existing onion) |
| `tor_binary` | tor binary for `managed` (default: `tor` on `PATH`) |
| `onion_host` | 56-character v3 onion for `external` |

Effects (applied by the extender, enforced on create/restore):

* the listener binds `127.0.0.1` only — nothing except tor can reach it;
* the callback address handed to agents becomes `<onion>:<port_bind>`;
* `managed` state lives under `<listener data dir>/tor-<listener name>/` (`torrc`, `data/`,
  `hidden_service/`, `tor.log`, `tor.stderr`); the onion survives teamserver restarts
  because the hidden-service directory is reused;
* `tor_mode` cannot be changed with *listener edit* — stop and create the listener again.

The server needs `tor` installed (`apt-get install -y tor` on Debian). A fresh data
directory bootstraps into the Tor network in 10–60 s; the create call blocks until the
onion address is published.

### gopher (Linux) agents

gopher dials every callback (tcp, mTLS, ws/wss) through a SOCKS5 proxy when Tor mode is
on. Agent config fields:

| field | default | meaning |
|---|---|---|
| `tor_enabled` | `false` | dial through SOCKS5; automatically `true` when the listener has `tor_mode` |
| `tor_socks_host` | `127.0.0.1` | SOCKS5 host **on the target** |
| `tor_socks_port` | `9050` | `9050` = tor service, `9150` = Tor Browser |

The target therefore needs a running tor (service or Tor Browser). Onion names are sent to
the proxy as domain names (ATYP 3) and resolved by Tor; nothing is resolved locally.

### Kharon (Windows) beacons

`tor_mode` on `KharonHTTP` rewrites the malleable profile itself: every callback's `hosts`
list is replaced with `<onion>:<port_bind>` (the beacon connects to the profile hosts), the
bind is forced to `127.0.0.1`, and the rewrite is re-applied on listener edit. `uploaded_file`
must be the **base64** of the profile JSON (`profiles/example1.json` ...). Kharon's HTTP
beacon uses WinINet, which has no SOCKS support, so beacon-side Tor is not available yet —
the server side (onion callback) is hidden, but the beacon still connects from the target's
own network. Beacon-side Tor for Windows is planned (Phase 4 of the stealth plan).

## 2. On-chain endpoint redundancy (`DomainRegistry` v2)

`contracts/contracts/DomainRegistry.sol` keeps the v1 API (`domain()`, `enabled()`, ...)
and adds:

* `endpoints()` — up to 16 full callback addresses (`xyz.onion:4444`, `wss://host/ws?k=..`);
* `setEndpoints(string[])` — owner write; `domain` is re-synced to the host of
  `endpoints[0]` so v1 gophers keep following the first entry;
* `DomainRegistryProxy` — ERC-1967 proxy + UUPS `upgradeTo` so the logic can be upgraded.

Deploy on Sepolia with the proxy (`PROXY=true`) and give agents the **proxy** address:

```bash
cd contracts && npm install
export ETH_RPC_URL=https://ethereum-sepolia-rpc.publicnode.com ETH_OWNER_KEY=0x...
DOMAIN=abc.onion ENABLED=true ENDPOINTS=abc.onion:4444,wss://tcp.example.com/ws?k=1 PROXY=true \
  npx hardhat run scripts/deploy.js --network sepolia
CONTRACT_ADDRESS=<proxy> ENDPOINTS=new.onion:4444 npx hardhat run scripts/set-endpoints.js --network sepolia
```

gopher behaviour (`src_gopher/chain.go`): with `chain_enabled` the gopher polls
`endpoints()` every `chain_poll_sec` and rotates through the list; an RPC error keeps the
previous list; an empty list falls back to the embedded callback addresses; a changed list
closes the active connection so the next check-in uses the new addresses. v1 contracts
(no `endpoints()`) still work through the legacy `domain()` rewrite.

MCP tools: `chain_info(contract, chain_id, rpc_urls)` and
`chain_publish(contract, endpoints, chain_id, rpc_urls)`. The deployer/owner key is
**configuration, not a parameter**: `chain_publish` reads it only from the server
environment variable `ETH_OWNER_KEY` (put it in `/opt/adaptix-mcp/mcp.env`, chmod 600 —
`start-mcp.sh` exports that file). Without it the tool returns calldata for an external
wallet. `ETH_RPC_URLS` (comma separated) overrides the default public Sepolia RPCs.
The Hardhat scripts and `chainctl` CLI use the same `ETH_OWNER_KEY` variable.

## 2b. Global configuration (reusable defaults)

The teamserver keeps one global config file, `data/chain.json` (GUI: **Settings → Global
configuration**, API: `POST /chain/config/get|set`, MCP: `global_config_get` /
`global_config_set`). It holds the on-chain resolver defaults (`enabled`, `domain`, `rpc`,
`chain_id`, `contract`, `poll_seconds`) and the reusable Tor defaults:

| key | used by | when |
|---|---|---|
| `tor_socks_host`, `tor_socks_port` | gopher payload builds | whenever the payload config omits them (GUI fields, API, MCP) |
| `tor_proxy` | `GopherTCP` / `KharonHTTP` listeners in `tor_mode=managed` | whenever the listener config leaves `tor_proxy` empty |

Rule: **global value by default, per-form override allowed** — anything set in the payload or
listener form wins; empty/zero means "use the global value", and if the global value is also
unset the builders fall back to their built-in defaults (`127.0.0.1:9050`, direct Internet).

## 2c. Embedded Tor client in the gopher (`tor_embedded`)

Payload option **Embed Tor client in the payload** (`"tor_embedded": true`, +1.2 MB): the gopher
carries a pure-Go Tor client ([cvsouth/tor-go](https://github.com/cvsouth/tor-go), MIT) and
starts it in-process at run-time — entry guards, link pinning, signed/fresh consensus,
circuit pool, onion introduction/rendezvous and a loopback SOCKS5 server on a random port.
The gopher's existing SOCKS5 dial path is pointed at it, so `.onion` callbacks need **no tor
service, no SOCKS proxy and no extra binary on the target**. `tor_socks_host/port` are ignored
in this mode; `tor_enabled` still forces *all* callbacks through Tor. Builds with
`-tags embedded_tor`; tor-go needs Go ≥ 1.26 so the builder sets `GOTOOLCHAIN=auto` (first build
downloads the toolchain via `GOPROXY`).

Upstream proxy / relay (`tor_dial_proxy`, GUI "Tor relay/proxy"): every connection of the
embedded client (directory bootstrap **and** relay links) can go through
`socks5://[user:pass@]host:port` or `http://host:port` (our tor-go fork
`ByebyDoggy/tor-go` branch `adaptix` gives the bootstrap a dialer hook). Measured
2026-12-29 from Shanghai: direct access to all directory authorities times out (IP block); a
plain SOCKS5 relay in HK connects but the Tor TLS handshake is torn down within seconds
(`first record does not look like a TLS handshake`) — the GFW fingerprints Tor TLS inside the
plaintext tunnel. A plaintext relay is therefore **not** enough from CN; the relay leg needs
its own TLS/obfuscation wrapper.

**TLS-wrapped relay (`socks5+tls://`)** — the relay is our own `extenders/tor_relay`
(`torrelay`: SOCKS5 inside TLS 1.3, user/pass auth, self-signed or Let's Encrypt certificate;
service file included; deployed on HK_dev as `torrelay.sweeper.channel:1080`); the payload sets `tor_dial_proxy` to
`socks5+tls://user:pass@host:port` (IP or domain) and either `tor_dial_pin` = SHA-256 (hex) of
the relay certificate's DER (self-signed relay, IP addresses require it) **or** no pin with a
domain whose certificate is CA-signed (system roots verification). The gopher dials the relay,
verifies, then speaks SOCKS5 inside; for the network this is one ordinary
HTTPS-looking connection. Measured from Shanghai: bootstrap through the HK relay succeeds
(`consensus OK in 17s`) and the gopher checks in through the onion service within ~45 s.

Limits: the embedded client bootstraps **directly** to the directory authorities (tor-go has no
upstream-proxy hook for the bootstrap yet), so it suits targets that can reach the Tor network.
CN-side targets keep using the relay/SOCKS path (`tor_socks_host` → relay) or a local proxy until
bridges (`pt`/`bridge` packages + lyrebird) are wired.

Verified: a Windows gopher generated on the Shanghai teamserver for listener `tor1` ran on a
clean machine and checked in through the onion service (agent `0863d9ed`).

## 3. Kharon malleable HTTP listener

`extenders/listener_kharon_http` and `extenders/agent_kharon` are vendored from
[entropy-z/Kharon](https://github.com/entropy-z/Kharon) at `699ece7`. Local changes:

* the `[DEBUG]`/`DEBUG:` prints that echoed profile and agent configuration to the
  teamserver console were removed;
* `\xHH` conversion now applies to `header`, `format`, `parameter` and `cookie` fields
  (upstream computed the bytes but assigned the unconverted string);
* `tor_mode` support as described above.

Build on Linux with the teamserver toolchain (plugins are Linux-only):

```bash
cd AdaptixServer
make -C extenders/listener_kharon_http && cp extenders/listener_kharon_http/dist/*.so extenders/listener_kharon_http/
make -C extenders/agent_kharon plugin && cp extenders/agent_kharon/dist/agent_kharon.so extenders/agent_kharon/
make -C extenders/agent_kharon agent        # needs nasm + clang (beacon sources)
```

## 4. Tests

```bash
# gopher + torutil + listeners (Go)
cd AdaptixServer/extenders/gopher_agent/src_gopher && GOWORK=off go test ./...
cd AdaptixServer/extenders/torutil && go test ./...            # Start() runs on Linux only
cd AdaptixServer/extenders/gopher_listener_tcp && go test ./...
cd AdaptixServer/extenders/listener_kharon_http && go test ./src_server/
# contract
cd contracts && npx hardhat test
# MCP
python -m pytest mcp/tests -q --ignore=mcp/tests/smoke_mcp.py
# end-to-end (docker): gopher -> SOCKS5 -> onion -> teamserver
docker run --rm -e GOPROXY=https://goproxy.cn,direct -v "$PWD/..:/w" \
  -v adaptix-gomod:/go/pkg/mod -v adaptix-gocache:/root/.cache/go-build \
  adaptix-builder:1.25.4 bash /w/build/stealth/e2e-gopher-tor.sh
```

## 5. Targets that cannot reach Tor directly (mainland China)

The teamserver side is solved by `tor_proxy` (tor bootstraps through an HTTP CONNECT proxy,
e.g. Clash). For the **target** side there are three layers, in order of preference:

1. **Remote SOCKS relay (works today, no target-side tor).** `tor_socks_host` may point at any
   host, so run a relay tor on a host that can reach the Tor network
   (`tor --SocksPort <relay-ip>:19050`) and restrict it with a firewall to the expected source
   ranges. Targets set `tor_socks_host=<relay-ip>` and reach the onion through the relay.
   The teamserver still only sees the hidden-service loopback address.
2. **Target-side tor with bridges.** torutil already writes `HTTPSProxy`; a follow-up adds
   `Bridge obfs4/snowflake` lines so a target-local tor can bootstrap where Tor is blocked.
3. **Mixed endpoint list as fallback.** `endpoints()` may combine `xyz.onion:4444` with
   `wss://cdn-domain/ws`; the gopher dials `.onion` entries through SOCKS5 and everything else
   directly, so an operator can keep a clearnet (CDN-fronted) callback alive next to the onion
   and drop it from the list once target-side Tor is available.

Relay defaults live in the global configuration (`tor_relay`, `tor_relay_pin`): every gopher
build without explicit `tor_dial_proxy`/`tor_dial_pin` gets them. Production relay:
`torrelay.sweeper.channel:1080` (Let's Encrypt, no pin needed).
