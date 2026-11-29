package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultResolvConfPath = "/etc/resolv.conf"
	defaultDNSTimeout     = 3 * time.Second
)

var defaultPublicDNSServers = []string{
	"1.1.1.1:53",
	"8.8.8.8:53",
}

// buildUpdateResolver returns nil so the standard Go/OS resolver is used whenever
// /etc/resolv.conf exists and is readable. On systems without /etc/resolv.conf
// (such as Android/Termux with CGO_ENABLED=0), it builds a Go DNS resolver that
// tries servers from SONIK_DNS, $PREFIX/etc/resolv.conf, or 1.1.1.1/8.8.8.8.
//
// SONIK_DNS is only consulted when the fallback resolver is needed.
func buildUpdateResolver() *net.Resolver {
	servers, needFallback := resolveDNSConfig(
		defaultResolvConfPath,
		os.Getenv("PREFIX"),
		os.Getenv("SONIK_DNS"),
	)
	if !needFallback {
		return nil
	}
	return newFallbackResolver(servers, defaultDNSTimeout)
}

// newUpdateHTTPClient builds the HTTP client for sonik update. When resolver is
// nil, it returns the unmodified default client behavior; when a fallback
// resolver is active, only DialContext is customized on a cloned DefaultTransport.
func newUpdateHTTPClient(resolver *net.Resolver) *http.Client {
	client := &http.Client{Timeout: 30 * time.Second}
	if resolver == nil {
		return client
	}

	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	}

	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Resolver:  resolver,
	}
	transport.DialContext = dialer.DialContext
	client.Transport = transport
	return client
}

// resolveDNSConfig decides whether a fallback resolver is required and returns
// the ordered list of host:port DNS servers to try.
//
// Precedence when resolvConfPath is missing or unreadable:
//  1. SONIK_DNS (exclusive when non-empty with at least one valid entry)
//  2. $PREFIX/etc/resolv.conf nameservers (when PREFIX is set and readable)
//  3. Public fallback resolvers: 1.1.1.1:53 and 8.8.8.8:53
func resolveDNSConfig(resolvConfPath string, prefix string, sonikDNS string) (servers []string, needFallback bool) {
	if isReadableFile(resolvConfPath) {
		return nil, false
	}

	if parsed := parseDNSList(sonikDNS); len(parsed) > 0 {
		return parsed, true
	}

	if prefix = strings.TrimSpace(prefix); prefix != "" {
		prefixResolvPath := filepath.Join(prefix, "etc", "resolv.conf")
		if content, err := os.ReadFile(prefixResolvPath); err == nil {
			if parsed := parseResolvConf(string(content)); len(parsed) > 0 {
				return parsed, true
			}
		}
	}

	fallback := make([]string, len(defaultPublicDNSServers))
	copy(fallback, defaultPublicDNSServers)
	return fallback, true
}

func isReadableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

func parseDNSList(raw string) []string {
	var servers []string
	seen := make(map[string]struct{})
	for _, part := range strings.Split(raw, ",") {
		addr, ok := normalizeDNSEntry(part, true)
		if !ok {
			continue
		}
		if _, dup := seen[addr]; dup {
			continue
		}
		seen[addr] = struct{}{}
		servers = append(servers, addr)
	}
	return servers
}

func parseResolvConf(content string) []string {
	var servers []string
	seen := make(map[string]struct{})
	for _, line := range strings.Split(content, "\n") {
		if idx := strings.IndexAny(line, "#;"); idx >= 0 {
			line = line[:idx]
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != "nameserver" {
			continue
		}
		addr, ok := normalizeDNSEntry(fields[1], false)
		if !ok {
			continue
		}
		if _, dup := seen[addr]; dup {
			continue
		}
		seen[addr] = struct{}{}
		servers = append(servers, addr)
	}
	return servers
}

func normalizeDNSEntry(raw string, allowHostname bool) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n/\\?#") {
		return "", false
	}

	// Support bracketed IPv6 literals without an explicit port such as [::1].
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		inner := s[1 : len(s)-1]
		if addr, err := netip.ParseAddr(inner); err == nil {
			return net.JoinHostPort(addr.String(), "53"), true
		}
		return "", false
	}

	if addr, err := netip.ParseAddr(s); err == nil {
		return net.JoinHostPort(addr.String(), "53"), true
	}

	host, port, err := net.SplitHostPort(s)
	if err == nil {
		if host == "" || !isValidPort(port) {
			return "", false
		}
		if addr, perr := netip.ParseAddr(host); perr == nil {
			return net.JoinHostPort(addr.String(), port), true
		}
		if allowHostname && isValidHostname(host) {
			return net.JoinHostPort(host, port), true
		}
		return "", false
	}

	if allowHostname && !strings.ContainsAny(s, ":[]") && isValidHostname(s) {
		return net.JoinHostPort(s, "53"), true
	}
	return "", false
}

func isValidPort(port string) bool {
	p, err := strconv.Atoi(port)
	return err == nil && p >= 1 && p <= 65535
}

func isValidHostname(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	if !strings.EqualFold(host, "localhost") && !strings.Contains(host, ".") {
		return false
	}
	labels := strings.Split(host, ".")
	allNumeric := true
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
			isDigit := c >= '0' && c <= '9'
			if !isAlpha && !isDigit && c != '-' {
				return false
			}
			if (i == 0 || i == len(label)-1) && c == '-' {
				return false
			}
			if !isDigit {
				allNumeric = false
			}
		}
	}
	// Reject malformed numeric quads such as 999.999.999.999 or 1.2.3.
	return !allNumeric
}

func newFallbackResolver(servers []string, perServerTimeout time.Duration) *net.Resolver {
	return newFallbackResolverWithDialer(servers, perServerTimeout, nil)
}

func newFallbackResolverWithDialer(
	servers []string,
	perServerTimeout time.Duration,
	dialContext func(ctx context.Context, network, address string) (net.Conn, error),
) *net.Resolver {
	if perServerTimeout <= 0 {
		perServerTimeout = defaultDNSTimeout
	}
	if dialContext == nil {
		d := &net.Dialer{}
		dialContext = d.DialContext
	}

	list := make([]string, len(servers))
	copy(list, servers)

	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			if network == "" {
				network = "udp"
			}
			conn, nextIdx, err := dialFirstServer(ctx, network, list, 0, perServerTimeout, dialContext)
			if err != nil {
				return nil, err
			}
			// Wait until Read/Write to handle connectionless UDP servers whose port
			// is closed or silent; DialContext returns nil on UDP connect().
			if nextIdx >= len(list) {
				return conn, nil
			}
			fc := &fallbackConn{
				conn:             conn,
				network:          network,
				servers:          list,
				nextIdx:          nextIdx,
				perServerTimeout: perServerTimeout,
				dialContext:      dialContext,
			}
			// Preserve net.PacketConn identity so Go's resolver uses UDP packet
			// framing (dnsPacketRoundTrip) rather than 2-byte length-prefixed TCP.
			if _, isPacket := conn.(net.PacketConn); isPacket {
				return &fallbackPacketConn{fallbackConn: fc}, nil
			}
			return fc, nil
		},
	}
}

func dialFirstServer(
	ctx context.Context,
	network string,
	servers []string,
	startIdx int,
	perServerTimeout time.Duration,
	dialContext func(ctx context.Context, network, address string) (net.Conn, error),
) (net.Conn, int, error) {
	if len(servers) == 0 || startIdx >= len(servers) {
		return nil, startIdx, errors.New("no DNS servers configured")
	}

	var lastErr error
	for i := startIdx; i < len(servers); i++ {
		attemptCtx, cancel := context.WithTimeout(ctx, perServerTimeout)
		conn, err := dialContext(attemptCtx, network, servers[i])
		cancel()
		if err == nil {
			return conn, i + 1, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, len(servers), lastErr
}

// fallbackConn wraps an active DNS socket and transparently retries subsequent
// servers if a UDP peer refuses or drops the initial query packet.
type fallbackConn struct {
	mu               sync.Mutex
	conn             net.Conn
	closed           bool
	network          string
	servers          []string
	nextIdx          int
	perServerTimeout time.Duration
	dialContext      func(ctx context.Context, network, address string) (net.Conn, error)
	readDeadline     time.Time
	writeDeadline    time.Time
	lastWrite        []byte
}

func (c *fallbackConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, net.ErrClosed
	}
	payload := make([]byte, len(b))
	copy(payload, b)
	c.lastWrite = payload
	cur := c.conn
	wd := c.writeDeadline
	c.mu.Unlock()

	n, err := cur.Write(b)
	if err == nil {
		return n, nil
	}

	lastErr := err
	for {
		if !wd.IsZero() && !time.Now().Before(wd) {
			return 0, lastErr
		}
		nextConn, ok, dialErr := c.advanceServer(wd)
		if !ok {
			if dialErr != nil {
				return 0, dialErr
			}
			return 0, lastErr
		}
		n, err = nextConn.Write(b)
		if err == nil {
			return n, nil
		}
		lastErr = err
	}
}

func (c *fallbackConn) Read(b []byte) (int, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, net.ErrClosed
	}
	cur := c.conn
	hasNext := c.nextIdx < len(c.servers)
	rd := c.readDeadline
	payload := c.lastWrite
	timeout := c.perServerTimeout
	c.mu.Unlock()

	if hasNext {
		_ = cur.SetReadDeadline(cappedDeadline(rd, timeout))
	} else if !rd.IsZero() {
		_ = cur.SetReadDeadline(rd)
	}

	n, err := cur.Read(b)
	if err == nil {
		return n, nil
	}

	lastErr := err
	if len(payload) == 0 || !hasNext {
		return n, err
	}

	for {
		c.mu.Lock()
		isClosed := c.closed
		rd = c.readDeadline
		c.mu.Unlock()
		if isClosed {
			return 0, net.ErrClosed
		}
		if !rd.IsZero() && !time.Now().Before(rd) {
			return 0, lastErr
		}

		nextConn, ok, dialErr := c.advanceServer(rd)
		if !ok {
			if dialErr != nil {
				return 0, dialErr
			}
			return 0, lastErr
		}

		if _, werr := nextConn.Write(payload); werr != nil {
			lastErr = werr
			continue
		}

		c.mu.Lock()
		moreLeft := c.nextIdx < len(c.servers)
		c.mu.Unlock()
		if moreLeft {
			_ = nextConn.SetReadDeadline(cappedDeadline(rd, timeout))
		} else if !rd.IsZero() {
			_ = nextConn.SetReadDeadline(rd)
		}

		n, err = nextConn.Read(b)
		if err == nil {
			return n, nil
		}
		lastErr = err
	}
}

func (c *fallbackConn) advanceServer(deadline time.Time) (net.Conn, bool, error) {
	c.mu.Lock()
	if c.closed || c.nextIdx >= len(c.servers) {
		c.mu.Unlock()
		return nil, false, nil
	}
	startIdx := c.nextIdx
	servers := c.servers
	network := c.network
	timeout := c.perServerTimeout
	dialFn := c.dialContext
	c.mu.Unlock()

	dialCtx := context.Background()
	var cancel context.CancelFunc
	if !deadline.IsZero() {
		dialCtx, cancel = context.WithDeadline(dialCtx, deadline)
		defer cancel()
	}

	newConn, newNextIdx, err := dialFirstServer(dialCtx, network, servers, startIdx, timeout, dialFn)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		if newConn != nil {
			_ = newConn.Close()
		}
		return nil, false, net.ErrClosed
	}
	c.nextIdx = newNextIdx
	if err != nil {
		return nil, false, err
	}
	if !c.writeDeadline.IsZero() {
		_ = newConn.SetWriteDeadline(c.writeDeadline)
	}
	if !c.readDeadline.IsZero() {
		_ = newConn.SetReadDeadline(c.readDeadline)
	}
	oldConn := c.conn
	c.conn = newConn
	if oldConn != nil {
		_ = oldConn.Close()
	}
	return newConn, true, nil
}

func cappedDeadline(callerDeadline time.Time, perServerTimeout time.Duration) time.Time {
	limit := time.Now().Add(perServerTimeout)
	if !callerDeadline.IsZero() && callerDeadline.Before(limit) {
		return callerDeadline
	}
	return limit
}

func (c *fallbackConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	cur := c.conn
	c.conn = nil
	c.mu.Unlock()
	if cur != nil {
		return cur.Close()
	}
	return nil
}

func (c *fallbackConn) LocalAddr() net.Addr {
	c.mu.Lock()
	cur := c.conn
	c.mu.Unlock()
	if cur == nil {
		return nil
	}
	return cur.LocalAddr()
}

func (c *fallbackConn) RemoteAddr() net.Addr {
	c.mu.Lock()
	cur := c.conn
	c.mu.Unlock()
	if cur == nil {
		return nil
	}
	return cur.RemoteAddr()
}

func (c *fallbackConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.writeDeadline = t
	cur := c.conn
	c.mu.Unlock()
	if cur != nil {
		return cur.SetDeadline(t)
	}
	return nil
}

func (c *fallbackConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	cur := c.conn
	c.mu.Unlock()
	if cur != nil {
		return cur.SetReadDeadline(t)
	}
	return nil
}

func (c *fallbackConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDeadline = t
	cur := c.conn
	c.mu.Unlock()
	if cur != nil {
		return cur.SetWriteDeadline(t)
	}
	return nil
}

type fallbackPacketConn struct {
	*fallbackConn
}

func (c *fallbackPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, err := c.Read(p)
	return n, c.RemoteAddr(), err
}

func (c *fallbackPacketConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	return c.Write(p)
}
