# torrelay — SOCKS5(-over-TLS) relay for gophers with the embedded Tor client

The gopher's in-process Tor client (`tor_embedded`) reaches the Tor network through this relay
when the target cannot connect directly (e.g. behind the GFW). The relay speaks SOCKS5 inside
TLS 1.3 (`tor_dial_proxy = socks5+tls://user:pass@host:port`), so the target's only outbound
connection looks like ordinary HTTPS; the relay never sees Tor keys or onion addresses.

    torrelay -listen 0.0.0.0:1080 -user axrelay -passfile /etc/torrelay/pass \
             -acme torrelay.sweeper.channel -acme-cache /var/lib/torrelay/acme  # Let's Encrypt (DNS-only A record)
    torrelay -listen 0.0.0.0:1080 -user axrelay -passfile /etc/torrelay/pass \
             -cert /etc/torrelay/relay.crt -key /etc/torrelay/relay.key      # self-signed (pin it)
    torrelay -listen 127.0.0.1:1080                                         # plain SOCKS5 (lab only)

Pin (self-signed mode): `openssl x509 -in relay.crt -outform DER | sha256sum` → `tor_dial_pin`.
With a CA certificate and a domain, leave the pin empty: the payload verifies the relay with
the system roots instead. Either value can be set once in the teamserver's global configuration
(`tor_relay`, `tor_relay_pin`) and overridden per payload.

Build: `make build` → `dist/torrelay` (static linux/amd64). Run under systemd (`torrelay.service`).
