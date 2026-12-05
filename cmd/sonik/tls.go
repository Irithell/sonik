package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const caBundleHint = "set SSL_CERT_FILE to a CA bundle file (Termux: $PREFIX/etc/tls/cert.pem)"

var defaultSystemCACertPaths = []string{
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/ssl/cert.pem",
	"/etc/pki/tls/certs/ca-bundle.crt",
	"/system/etc/security/cacerts",
}

// newUpdateHTTPClientWithRoots returns an HTTP client for sonik update.
// When both resolver and roots are nil, behavior is identical to &http.Client{Timeout: 30s}.
// Standard Go env vars SSL_CERT_FILE and SSL_CERT_DIR are honored by the first
// attempt (and as the base of x509.SystemCertPool on retry) with full TLS verification.
func newUpdateHTTPClientWithRoots(resolver *net.Resolver, roots *x509.CertPool) *http.Client {
	client := &http.Client{Timeout: 30 * time.Second}
	if resolver == nil && roots == nil {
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

	if resolver != nil {
		dialer := &net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
			Resolver:  resolver,
		}
		transport.DialContext = dialIPv4First(dialer.DialContext)
	}
	if roots != nil {
		transport.TLSClientConfig = &tls.Config{
			RootCAs:    roots,
			MinVersion: tls.VersionTLS12,
		}
	}

	client.Transport = transport
	return client
}

// dialIPv4First is used with the fallback resolver (Android/Termux). Some mobile networks
// never answer AAAA queries sent to public DNS servers, and Go waits for that query to time
// out (about 20 s) before using the A records. Dialing tcp4 asks only for A records; plain
// tcp is tried only when IPv4 fails, for networks without IPv4.
func dialIPv4First(dial func(ctx context.Context, network, address string) (net.Conn, error)) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" {
			return dial(ctx, network, address)
		}
		conn, err := dial(ctx, "tcp4", address)
		if err == nil || ctx.Err() != nil {
			return conn, err
		}
		return dial(ctx, network, address)
	}
}

func fetchLatestReleaseWithCABackup(
	baseClient *http.Client,
	resolver *net.Resolver,
	apiURL string,
) (githubRelease, *http.Client, error) {
	return fetchLatestReleaseWithFallback(
		baseClient,
		func(pool *x509.CertPool) *http.Client {
			return newUpdateHTTPClientWithRoots(resolver, pool)
		},
		apiURL,
		os.Getenv("PREFIX"),
		defaultSystemCACertPaths,
	)
}

func fetchLatestReleaseWithFallback(
	baseClient *http.Client,
	buildRetryClient func(pool *x509.CertPool) *http.Client,
	apiURL string,
	prefix string,
	candidatePaths []string,
) (githubRelease, *http.Client, error) {
	rel, firstErr := fetchLatestRelease(baseClient, apiURL)
	if firstErr == nil {
		return rel, baseClient, nil
	}
	if !isUnknownAuthorityError(firstErr) {
		return githubRelease{}, nil, firstErr
	}

	pool, ok := loadFallbackCertPool(prefix, candidatePaths)
	if !ok {
		return githubRelease{}, nil, withCABundleHint(firstErr)
	}

	retryClient := buildRetryClient(pool)
	rel, retryErr := fetchLatestRelease(retryClient, apiURL)
	if retryErr != nil {
		// Report the retry's own error: once the CA bundle is trusted, the failure can be
		// something else entirely (rate limit, timeout) that the hint would hide.
		if isUnknownAuthorityError(retryErr) {
			return githubRelease{}, nil, withCABundleHint(retryErr)
		}
		return githubRelease{}, nil, retryErr
	}
	return rel, retryClient, nil
}

// isUnknownAuthorityError matches unknown/missing CA root failures returned by
// Go's TLS handshake without retrying unrelated errors (e.g. connection refused
// or hostname mismatches). On Go 1.23+, tls.CertificateVerificationError wraps
// x509.UnknownAuthorityError.
func isUnknownAuthorityError(err error) bool {
	var unknownAuth x509.UnknownAuthorityError
	if errors.As(err, &unknownAuth) {
		return true
	}
	var sysRoots x509.SystemRootsError
	return errors.As(err, &sysRoots)
}

func withCABundleHint(err error) error {
	return fmt.Errorf("%w; %s", err, caBundleHint)
}

// existingCACertFiles returns existing CA certificate files in strict order:
//  1. $PREFIX/etc/tls/cert.pem (only when PREFIX is non-empty)
//  2. $PREFIX/etc/ssl/certs/ca-certificates.crt (only when PREFIX is non-empty)
//  3. candidatePaths (regular files directly, and regular files inside directory entries)
func existingCACertFiles(prefix string, candidatePaths []string) []string {
	var candidates []string
	if trimmed := strings.TrimSpace(prefix); trimmed != "" {
		candidates = append(
			candidates,
			filepath.Join(trimmed, "etc", "tls", "cert.pem"),
			filepath.Join(trimmed, "etc", "ssl", "certs", "ca-certificates.crt"),
		)
	}
	candidates = append(candidates, candidatePaths...)

	var existing []string
	seen := make(map[string]struct{})
	addFile := func(path string) {
		if _, dup := seen[path]; dup {
			return
		}
		seen[path] = struct{}{}
		existing = append(existing, path)
	}

	for _, path := range candidates {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			if info.Mode().IsRegular() {
				addFile(path)
			}
			continue
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			fullPath := filepath.Join(path, entry.Name())
			entryInfo, err := os.Stat(fullPath)
			if err != nil || entryInfo.IsDir() || !entryInfo.Mode().IsRegular() {
				continue
			}
			addFile(fullPath)
		}
	}
	return existing
}

func loadFallbackCertPool(prefix string, candidatePaths []string) (*x509.CertPool, bool) {
	files := existingCACertFiles(prefix, candidatePaths)
	if len(files) == 0 {
		return nil, false
	}

	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}

	loadedAny := false
	for _, path := range files {
		pemBytes, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		if pool.AppendCertsFromPEM(pemBytes) {
			loadedAny = true
		}
	}
	if !loadedAny {
		return nil, false
	}
	return pool, true
}
