// Package torutil manages a tor process that exposes a loopback TCP listener as a v3
// hidden service. It is shared by the listener extenders (gopher/beacon/kharon) so each
// "tor_mode" listener owns one tor process, one torrc and one hidden-service directory.
package torutil

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Process is a managed tor instance.
type Process struct {
	cmd   *exec.Cmd
	dir   string
	onion string
}

// Onion returns the published v3 onion hostname (without port).
func (p *Process) Onion() string { return p.onion }

// Dir returns the tor state directory (torrc, data, hidden_service, tor.log).
func (p *Process) Dir() string { return p.dir }

// IsOnion reports whether s is a syntactically valid v3 onion hostname (56 base32 chars + ".onion").
func IsOnion(s string) bool {
	if !strings.HasSuffix(s, ".onion") {
		return false
	}
	h := strings.TrimSuffix(s, ".onion")
	if len(h) != 56 {
		return false
	}
	for _, c := range h {
		if !(c >= 'a' && c <= 'z') && !(c >= '2' && c <= '7') {
			return false
		}
	}
	return true
}

// OnionAddress joins an onion hostname and the port clients should use ("host:port").
func OnionAddress(onion string, port int) string {
	return fmt.Sprintf("%s:%d", onion, port)
}

// ValidProxy reports whether s is "" or a "host:port" usable as tor HTTPSProxy.
func ValidProxy(s string) bool {
	if s == "" {
		return true
	}
	h, p, err := net.SplitHostPort(s)
	if err != nil || h == "" {
		return false
	}
	n, err := strconv.Atoi(p)
	return err == nil && n > 0 && n <= 65535
}

// WriteTorrc renders a minimal torrc. hiddenPort is the port clients use on the onion
// address (e.g. 80); localPort is the loopback port the listener actually binds.
// socksPort 0 disables the SOCKS port (the server side only needs the hidden service).
// proxy ("host:port") makes tor reach the Tor network through an HTTP CONNECT proxy.
func WriteTorrc(dir string, socksPort, hiddenPort, localPort int, proxy string) (string, error) {
	if !ValidProxy(proxy) {
		return "", fmt.Errorf("torutil: invalid proxy %q (want host:port)", proxy)
	}
	socks := "SocksPort 0"
	if socksPort > 0 {
		socks = fmt.Sprintf("SocksPort 127.0.0.1:%d", socksPort)
	}
	rcProxy := ""
	if proxy != "" {
		rcProxy = fmt.Sprintf("HTTPSProxy %s\n", proxy)
	}
	rc := fmt.Sprintf("DataDirectory %s\n%s\n%sHiddenServiceDir %s\nHiddenServicePort %d 127.0.0.1:%d\nLog notice file %s\n",
		filepath.Join(dir, "data"), socks, rcProxy, filepath.Join(dir, "hidden_service"), hiddenPort, localPort, filepath.Join(dir, "tor.log"))
	p := filepath.Join(dir, "torrc")
	if err := os.WriteFile(p, []byte(rc), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// WaitOnion blocks until <dir>/hidden_service/hostname contains a valid v3 onion address.
// On timeout the error carries the last log lines so a misconfigured torrc is obvious.
func WaitOnion(dir string, wait time.Duration) (string, error) {
	hp := filepath.Join(dir, "hidden_service", "hostname")
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(hp); err == nil {
			s := strings.TrimSpace(string(b))
			if IsOnion(s) {
				return s, nil
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return "", fmt.Errorf("torutil: no hidden_service/hostname under %s within %s: %s", dir, wait, logTail(dir))
}

// logTail returns the last lines of tor.stderr (startup/config errors) and tor.log.
func logTail(dir string) string {
	var out []string
	for _, name := range []string{"tor.stderr", "tor.log"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || len(bytes.TrimSpace(b)) == 0 {
			continue
		}
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(lines) > 4 {
			lines = lines[len(lines)-4:]
		}
		out = append(out, name+": "+strings.Join(lines, " | "))
	}
	if len(out) == 0 {
		return "(no tor log written)"
	}
	return strings.Join(out, " ; ")
}

// Start launches `bin -f <torrc>` and blocks until the onion address is published.
func Start(bin, dir string, socksPort, hiddenPort, localPort int, wait time.Duration) (*Process, error) {
	return StartWithProxy(bin, dir, socksPort, hiddenPort, localPort, "", wait)
}

// StartWithProxy is Start with an outbound HTTP CONNECT proxy ("host:port") for tor, for
// hosts that can only reach the Internet through a local proxy (e.g. mainland China).
func StartWithProxy(bin, dir string, socksPort, hiddenPort, localPort int, proxy string, wait time.Duration) (*Process, error) {
	if bin == "" {
		bin = "tor"
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	rc, err := WriteTorrc(dir, socksPort, hiddenPort, localPort, proxy)
	if err != nil {
		return nil, err
	}
	// tor only writes tor.log after the config parses; keep its stderr for config errors
	errFile, err := os.OpenFile(filepath.Join(dir, "tor.stderr"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer errFile.Close()
	cmd := exec.Command(bin, "-f", rc)
	cmd.Stdout = errFile
	cmd.Stderr = errFile
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("torutil: start %s: %w", bin, err)
	}
	p := &Process{cmd: cmd, dir: dir}
	onion, err := WaitOnion(dir, wait)
	if err != nil {
		_ = p.Stop()
		return nil, err
	}
	p.onion = onion
	return p, nil
}

// Stop kills the tor process. Safe to call multiple times or on a nil Process.
func (p *Process) Stop() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	_ = p.cmd.Process.Kill()
	_, _ = p.cmd.Process.Wait()
	_ = p.cmd.Wait()
	p.cmd = nil
	return nil
}

// GlobalConfigFileName is the teamserver's global configuration file (chain + reusable
// Tor defaults), stored next to the listener data directory.
const GlobalConfigFileName = "chain.json"

// ProxyFromGlobals returns the server-side tor HTTPSProxy ("host:port") from the teamserver's
// global config, or "" when unset/invalid. listenerDataDir is the extenders' listener data
// directory (<data>/listener); the file lives one level up.
func ProxyFromGlobals(listenerDataDir string) string {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(listenerDataDir), GlobalConfigFileName))
	if err != nil {
		return ""
	}
	var cfg struct {
		TorProxy string `json:"tor_proxy"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return ""
	}
	cfg.TorProxy = strings.TrimSpace(cfg.TorProxy)
	if !ValidProxy(cfg.TorProxy) {
		return ""
	}
	return cfg.TorProxy
}
