package remote

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// Allowlist is the operator-supplied set of destinations remotes may reach.
// Entries are CIDRs/IPs (any port) or hostnames with an optional port.
type Allowlist struct {
	prefixes []netip.Prefix
	hosts    []hostEntry
	raw      []string
}

type hostEntry struct {
	name string // lower-case, no trailing dot
	port int    // 0 = any
}

// ParseAllowlist parses a comma-separated allowlist.
func ParseAllowlist(s string) (*Allowlist, error) {
	a := &Allowlist{}
	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		a.raw = append(a.raw, item)

		if p, err := netip.ParsePrefix(item); err == nil {
			a.prefixes = append(a.prefixes, p.Masked())
			continue
		}
		if ip, err := netip.ParseAddr(item); err == nil {
			a.prefixes = append(a.prefixes, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}

		host, port := item, 0
		if h, p, err := net.SplitHostPort(item); err == nil {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return nil, fmt.Errorf("invalid port in %q", item)
			}
			host, port = h, n
		}
		host = normHost(host)
		if host == "" || strings.ContainsAny(host, "/*") {
			return nil, fmt.Errorf("invalid allowlist entry %q (wildcards are not supported)", item)
		}
		a.hosts = append(a.hosts, hostEntry{name: host, port: port})
	}
	return a, nil
}

// Empty reports whether nothing is allowed.
func (a *Allowlist) Empty() bool { return len(a.prefixes) == 0 && len(a.hosts) == 0 }

// Entries returns the configured entries for display.
func (a *Allowlist) Entries() []string { return append(make([]string, 0, len(a.raw)), a.raw...) }

func normHost(h string) string { return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".") }

// ErrNotAllowed is returned when a destination is outside the allowlist.
var ErrNotAllowed = errors.New("remote: destination is not in FB_REMOTES_ALLOW")

// Resolver looks up host addresses. net.DefaultResolver satisfies it.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Resolve checks host:port against the allowlist and returns the address to
// dial. A hostname is resolved once and *every* returned address must be
// allowed (a hostname entry allows whatever it resolves to). Callers must dial
// the returned address, not the hostname, so a second DNS answer cannot
// redirect the connection (DNS rebinding).
func (a *Allowlist) Resolve(ctx context.Context, r Resolver, host string, port int) (netip.AddrPort, error) {
	if port < 1 || port > 65535 {
		return netip.AddrPort{}, fmt.Errorf("remote: invalid port %d", port)
	}
	host = normHost(host)
	if host == "" {
		return netip.AddrPort{}, errors.New("remote: empty host")
	}

	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if a.ipAllowed(ip) {
			return netip.AddrPortFrom(ip, uint16(port)), nil
		}
		return netip.AddrPort{}, ErrNotAllowed
	}

	nameAllowed := a.hostAllowed(host, port)
	addrs, err := r.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("remote: resolve %s: %w", host, err)
	}
	if len(addrs) == 0 {
		return netip.AddrPort{}, fmt.Errorf("remote: %s has no addresses", host)
	}
	for i := range addrs {
		addrs[i] = addrs[i].Unmap()
		if !nameAllowed && !a.ipAllowed(addrs[i]) {
			return netip.AddrPort{}, ErrNotAllowed
		}
	}
	return netip.AddrPortFrom(addrs[0], uint16(port)), nil
}

func (a *Allowlist) ipAllowed(ip netip.Addr) bool {
	for _, p := range a.prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func (a *Allowlist) hostAllowed(host string, port int) bool {
	for _, h := range a.hosts {
		if h.name == host && (h.port == 0 || h.port == port) {
			return true
		}
	}
	return false
}
