package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
)

func TestExistingCACertFiles(t *testing.T) {
	t.Run("PREFIX defined with files preserves exact candidate order", func(t *testing.T) {
		root := t.TempDir()
		prefix := filepath.Join(root, "prefix")
		prefixTLS := filepath.Join(prefix, "etc", "tls", "cert.pem")
		prefixSSL := filepath.Join(prefix, "etc", "ssl", "certs", "ca-certificates.crt")
		sysA := filepath.Join(root, "sys-a.crt")
		sysB := filepath.Join(root, "sys-b.pem")
		cacertsDir := filepath.Join(root, "cacerts")
		cacertFile1 := filepath.Join(cacertsDir, "11111111.0")
		cacertFile2 := filepath.Join(cacertsDir, "22222222.0")

		for _, f := range []string{prefixTLS, prefixSSL, sysA, sysB, cacertFile1, cacertFile2} {
			if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte("cert"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(cacertsDir, "nested-dir"), 0o755); err != nil {
			t.Fatal(err)
		}

		missingSys := filepath.Join(root, "missing.crt")
		got := existingCACertFiles(prefix, []string{sysA, missingSys, sysB, cacertsDir})
		want := []string{prefixTLS, prefixSSL, sysA, sysB, cacertFile1, cacertFile2}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("PREFIX defined without files skips missing prefix entries", func(t *testing.T) {
		root := t.TempDir()
		prefix := filepath.Join(root, "empty-prefix")
		if err := os.MkdirAll(prefix, 0o755); err != nil {
			t.Fatal(err)
		}
		sysFile := filepath.Join(root, "ca-bundle.crt")
		if err := os.WriteFile(sysFile, []byte("cert"), 0o644); err != nil {
			t.Fatal(err)
		}

		got := existingCACertFiles(prefix, []string{filepath.Join(root, "nope"), sysFile})
		want := []string{sysFile}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("only cacerts directory present returns regular files inside it", func(t *testing.T) {
		root := t.TempDir()
		cacertsDir := filepath.Join(root, "system-cacerts")
		f1 := filepath.Join(cacertsDir, "00673b5b.0")
		f2 := filepath.Join(cacertsDir, "04f60c28.0")
		for _, f := range []string{f1, f2} {
			if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte("cert"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		got := existingCACertFiles("", []string{
			filepath.Join(root, "missing-1"),
			filepath.Join(root, "missing-2"),
			cacertsDir,
		})
		want := []string{f1, f2}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("no candidates present returns nil", func(t *testing.T) {
		root := t.TempDir()
		got := existingCACertFiles(filepath.Join(root, "missing-prefix"), []string{
			filepath.Join(root, "a"),
			filepath.Join(root, "b"),
		})
		if len(got) != 0 {
			t.Fatalf("expected no candidates, got %v", got)
		}
	})
}

func newEmptyRootsHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    x509.NewCertPool(),
				MinVersion: tls.VersionTLS12,
			},
		},
	}
}

func serverCertPEM(t *testing.T, srv *httptest.Server) []byte {
	t.Helper()
	cert := srv.Certificate()
	if cert == nil {
		t.Fatal("httptest server has nil Certificate()")
	}
	return pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: cert.Raw,
	})
}

func newEphemeralTLSServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ecdsa key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(42),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create self-signed cert: %v", err)
	}
	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{der},
			PrivateKey:  key,
		}},
		MinVersion: tls.VersionTLS12,
	}
	srv.StartTLS()
	return srv
}

func TestFetchLatestReleaseWithFallback(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"tag_name":"v0.2.3"}`))
		case "/checksums.sha256":
			_, _ = w.Write([]byte("deadbeef  sonik-linux-amd64\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Run("records Go 1.23 unknown authority error types and appends hint when no candidates exist", func(t *testing.T) {
		baseClient := newEmptyRootsHTTPClient()
		var retryCalls atomic.Int32

		_, _, err := fetchLatestReleaseWithFallback(
			baseClient,
			func(pool *x509.CertPool) *http.Client {
				retryCalls.Add(1)
				return newUpdateHTTPClientWithRoots(nil, pool)
			},
			srv.URL+"/releases/latest",
			filepath.Join(t.TempDir(), "missing-prefix"),
			[]string{filepath.Join(t.TempDir(), "missing-ca.crt")},
		)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if retryCalls.Load() != 0 {
			t.Fatalf("expected 0 retry client builds when no candidates exist, got %d", retryCalls.Load())
		}

		var certVerifyErr *tls.CertificateVerificationError
		var unknownAuthErr x509.UnknownAuthorityError
		hasCertVerify := errors.As(err, &certVerifyErr)
		hasUnknownAuth := errors.As(err, &unknownAuthErr)
		t.Logf("captured errors.As(*tls.CertificateVerificationError)=%v, errors.As(x509.UnknownAuthorityError)=%v, err=%v",
			hasCertVerify, hasUnknownAuth, err)
		if !hasCertVerify || !hasUnknownAuth {
			t.Fatalf("expected both *tls.CertificateVerificationError and x509.UnknownAuthorityError, got certVerify=%v unknownAuth=%v (%v)",
				hasCertVerify, hasUnknownAuth, err)
		}
		if !strings.Contains(err.Error(), caBundleHint) {
			t.Fatalf("expected error message to include hint %q, got %q", caBundleHint, err.Error())
		}
		if code := serrors.ExtractCode(err); code != serrors.CodeInvalidRequest {
			t.Fatalf("ExtractCode = %s, want %s", code, serrors.CodeInvalidRequest)
		}
	})

	t.Run("loads candidate PEM under PREFIX (with extra non-PEM text) on single retry and reuses client", func(t *testing.T) {
		prefix := t.TempDir()
		certPath := filepath.Join(prefix, "etc", "tls", "cert.pem")
		if err := os.MkdirAll(filepath.Dir(certPath), 0o755); err != nil {
			t.Fatal(err)
		}
		// Include extra text outside PEM boundaries to match Android/OpenSSL bundle headers.
		bundle := append([]byte("# Android/Termux CA header\nSubject: Test\n"), serverCertPEM(t, srv)...)
		if err := os.WriteFile(certPath, bundle, 0o644); err != nil {
			t.Fatal(err)
		}

		baseClient := newEmptyRootsHTTPClient()
		var retryCalls atomic.Int32

		rel, winningClient, err := fetchLatestReleaseWithFallback(
			baseClient,
			func(pool *x509.CertPool) *http.Client {
				retryCalls.Add(1)
				return newUpdateHTTPClientWithRoots(nil, pool)
			},
			srv.URL+"/releases/latest",
			prefix,
			nil,
		)
		if err != nil {
			t.Fatalf("expected fallback retry to succeed, got: %v", err)
		}
		if retryCalls.Load() != 1 {
			t.Fatalf("expected exactly 1 retry attempt, got %d", retryCalls.Load())
		}
		if rel.TagName != "v0.2.3" {
			t.Fatalf("TagName = %q, want v0.2.3", rel.TagName)
		}
		if winningClient == nil || winningClient == baseClient {
			t.Fatal("expected winning client to be the newly constructed retry client")
		}

		data, err := downloadBytes(winningClient, srv.URL+"/checksums.sha256", maxChecksumsBytes)
		if err != nil {
			t.Fatalf("downloadBytes with winning client failed: %v", err)
		}
		if !strings.Contains(string(data), "sonik-linux-amd64") {
			t.Fatalf("unexpected downloaded content %q", string(data))
		}
	})

	t.Run("non-certificate error does not trigger second attempt or append CA hint", func(t *testing.T) {
		closedSrv := httptest.NewTLSServer(http.NewServeMux())
		closedURL := closedSrv.URL + "/releases/latest"
		closedSrv.Close()

		prefix := t.TempDir()
		certPath := filepath.Join(prefix, "etc", "tls", "cert.pem")
		if err := os.MkdirAll(filepath.Dir(certPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(certPath, serverCertPEM(t, srv), 0o644); err != nil {
			t.Fatal(err)
		}

		var retryCalls atomic.Int32
		_, _, err := fetchLatestReleaseWithFallback(
			newEmptyRootsHTTPClient(),
			func(pool *x509.CertPool) *http.Client {
				retryCalls.Add(1)
				return newUpdateHTTPClientWithRoots(nil, pool)
			},
			closedURL,
			prefix,
			nil,
		)
		if err == nil {
			t.Fatal("expected connection error, got nil")
		}
		if retryCalls.Load() != 0 {
			t.Fatalf("expected 0 retries for non-certificate error, got %d", retryCalls.Load())
		}
		if strings.Contains(err.Error(), caBundleHint) {
			t.Fatalf("did not expect CA hint on non-certificate error, got %q", err.Error())
		}
	})

	t.Run("second client preserves certificate verification and rejects untrusted server", func(t *testing.T) {
		otherSrv := newEphemeralTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"tag_name":"v9.9.9"}`))
		}))
		defer otherSrv.Close()

		// Candidate file contains only srv's certificate, NOT otherSrv's certificate.
		prefix := t.TempDir()
		certPath := filepath.Join(prefix, "etc", "tls", "cert.pem")
		if err := os.MkdirAll(filepath.Dir(certPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(certPath, serverCertPEM(t, srv), 0o644); err != nil {
			t.Fatal(err)
		}

		// Verify directly that the fallback client rejects otherSrv.
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(serverCertPEM(t, srv)) {
			t.Fatal("failed to add srv cert to pool")
		}
		directRetryClient := newUpdateHTTPClientWithRoots(nil, pool)
		_, directErr := fetchLatestRelease(directRetryClient, otherSrv.URL)
		var unknownAuth x509.UnknownAuthorityError
		if !errors.As(directErr, &unknownAuth) {
			t.Fatalf("expected fallback client to reject untrusted cert with UnknownAuthorityError, got %v", directErr)
		}

		// Verify fetchLatestReleaseWithFallback attempts once, fails verification, and returns original error + hint.
		var retryCalls atomic.Int32
		_, _, err := fetchLatestReleaseWithFallback(
			newEmptyRootsHTTPClient(),
			func(loadedPool *x509.CertPool) *http.Client {
				retryCalls.Add(1)
				return newUpdateHTTPClientWithRoots(nil, loadedPool)
			},
			otherSrv.URL,
			prefix,
			nil,
		)
		if err == nil {
			t.Fatal("expected error for untrusted server, got nil")
		}
		if retryCalls.Load() != 1 {
			t.Fatalf("expected exactly 1 retry attempt, got %d", retryCalls.Load())
		}
		if !strings.Contains(err.Error(), caBundleHint) {
			t.Fatalf("expected CA hint on failed retry, got %q", err.Error())
		}
	})
}

func TestDialIPv4First(t *testing.T) {
	var calls []string
	fake := func(failTCP4 bool) func(ctx context.Context, network, address string) (net.Conn, error) {
		return func(ctx context.Context, network, address string) (net.Conn, error) {
			calls = append(calls, network)
			if network == "tcp4" && failTCP4 {
				return nil, errors.New("no IPv4")
			}
			c1, c2 := net.Pipe()
			_ = c2.Close()
			return c1, nil
		}
	}

	calls = nil
	if _, err := dialIPv4First(fake(false))(context.Background(), "tcp", "github.com:443"); err != nil || !reflect.DeepEqual(calls, []string{"tcp4"}) {
		t.Fatalf("expected a single tcp4 dial, got %v err=%v", calls, err)
	}

	calls = nil
	if _, err := dialIPv4First(fake(true))(context.Background(), "tcp", "github.com:443"); err != nil || !reflect.DeepEqual(calls, []string{"tcp4", "tcp"}) {
		t.Fatalf("expected tcp4 then tcp, got %v err=%v", calls, err)
	}

	calls = nil
	if _, err := dialIPv4First(fake(true))(context.Background(), "udp", "8.8.8.8:53"); err != nil || !reflect.DeepEqual(calls, []string{"udp"}) {
		t.Fatalf("expected other networks to pass through, got %v err=%v", calls, err)
	}
}

func TestFetchLatestReleaseWithFallback_ReportsRetryError(t *testing.T) {
	srv := newEphemeralTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	prefix := t.TempDir()
	certPath := filepath.Join(prefix, "etc", "tls", "cert.pem")
	if err := os.MkdirAll(filepath.Dir(certPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, serverCertPEM(t, srv), 0o644); err != nil {
		t.Fatal(err)
	}

	_, _, err := fetchLatestReleaseWithFallback(
		newEmptyRootsHTTPClient(),
		func(pool *x509.CertPool) *http.Client { return newUpdateHTTPClientWithRoots(nil, pool) },
		srv.URL+"/releases/latest",
		prefix,
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "status 403") {
		t.Fatalf("expected the retry's 403 error, got %v", err)
	}
	if strings.Contains(err.Error(), caBundleHint) || isUnknownAuthorityError(err) {
		t.Fatalf("expected no certificate error or CA hint once the bundle is trusted, got %q", err.Error())
	}
}
