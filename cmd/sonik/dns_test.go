package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestResolveDNSConfig(t *testing.T) {
	t.Run("standard resolv.conf present disables fallback and ignores SONIK_DNS", func(t *testing.T) {
		dir := t.TempDir()
		stdPath := filepath.Join(dir, "resolv.conf")
		if err := os.WriteFile(stdPath, []byte("nameserver 127.0.0.53\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		prefixDir := filepath.Join(dir, "prefix")
		if err := os.MkdirAll(filepath.Join(prefixDir, "etc"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(prefixDir, "etc", "resolv.conf"), []byte("nameserver 9.9.9.9\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		servers, needFallback := resolveDNSConfig(stdPath, prefixDir, "1.0.0.1, 8.8.4.4")
		if needFallback {
			t.Fatalf("expected needFallback=false when standard resolv.conf is readable, got true (servers=%v)", servers)
		}
		if servers != nil {
			t.Fatalf("expected nil servers when standard resolv.conf is used, got %v", servers)
		}
	})

	t.Run("missing resolv.conf with SONIK_DNS uses only SONIK_DNS", func(t *testing.T) {
		dir := t.TempDir()
		missingStd := filepath.Join(dir, "missing-resolv.conf")
		prefixDir := filepath.Join(dir, "prefix")
		if err := os.MkdirAll(filepath.Join(prefixDir, "etc"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(prefixDir, "etc", "resolv.conf"), []byte("nameserver 9.9.9.9\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		servers, needFallback := resolveDNSConfig(missingStd, prefixDir, "1.1.1.1, 8.8.8.8:5353")
		if !needFallback {
			t.Fatal("expected needFallback=true")
		}
		want := []string{"1.1.1.1:53", "8.8.8.8:5353"}
		if !reflect.DeepEqual(servers, want) {
			t.Fatalf("got servers %v, want %v", servers, want)
		}
	})

	t.Run("missing resolv.conf with PREFIX resolv.conf reads IPv4 and IPv6 nameservers", func(t *testing.T) {
		dir := t.TempDir()
		missingStd := filepath.Join(dir, "missing-resolv.conf")
		prefixDir := filepath.Join(dir, "prefix")
		if err := os.MkdirAll(filepath.Join(prefixDir, "etc"), 0o755); err != nil {
			t.Fatal(err)
		}
		content := strings.Join([]string{
			"# Termux resolver config",
			"nameserver 9.9.9.9",
			"nameserver ::1",
		}, "\n")
		if err := os.WriteFile(filepath.Join(prefixDir, "etc", "resolv.conf"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}

		servers, needFallback := resolveDNSConfig(missingStd, prefixDir, "")
		if !needFallback {
			t.Fatal("expected needFallback=true")
		}
		want := []string{"9.9.9.9:53", "[::1]:53"}
		if !reflect.DeepEqual(servers, want) {
			t.Fatalf("got servers %v, want %v", servers, want)
		}
	})

	t.Run("missing resolv.conf and missing PREFIX file falls back to 1.1.1.1 and 8.8.8.8", func(t *testing.T) {
		dir := t.TempDir()
		missingStd := filepath.Join(dir, "missing-resolv.conf")
		missingPrefix := filepath.Join(dir, "missing-prefix")

		servers, needFallback := resolveDNSConfig(missingStd, missingPrefix, "")
		if !needFallback {
			t.Fatal("expected needFallback=true")
		}
		want := []string{"1.1.1.1:53", "8.8.8.8:53"}
		if !reflect.DeepEqual(servers, want) {
			t.Fatalf("got servers %v, want %v", servers, want)
		}
	})

	t.Run("malformed entries and comments are discarded", func(t *testing.T) {
		dir := t.TempDir()
		missingStd := filepath.Join(dir, "missing-resolv.conf")

		sonikDNS := " , , not-an-ip, 999.999.999.999, 1.1.1.1:0, 1.1.1.1:99999, :53, [::1, 208.67.222.222, [2606:4700:4700::1111]:5353 "
		servers, needFallback := resolveDNSConfig(missingStd, "", sonikDNS)
		if !needFallback {
			t.Fatal("expected needFallback=true")
		}
		want := []string{"208.67.222.222:53", "[2606:4700:4700::1111]:5353"}
		if !reflect.DeepEqual(servers, want) {
			t.Fatalf("got SONIK_DNS servers %v, want %v", servers, want)
		}

		prefixDir := filepath.Join(dir, "prefix")
		if err := os.MkdirAll(filepath.Join(prefixDir, "etc"), 0o755); err != nil {
			t.Fatal(err)
		}
		resolvContent := strings.Join([]string{
			"# comment line",
			"; semicolon comment",
			"search localdomain",
			"nameserver",
			"nameserver not-an-ip",
			"nameserver 999.999.999.999",
			"nameserver 4.4.4.4 trailing-garbage",
			"nameserver 1.0.0.1 # inline comment",
			"nameserver 2620:fe::fe ; inline semicolon comment",
		}, "\n")
		if err := os.WriteFile(filepath.Join(prefixDir, "etc", "resolv.conf"), []byte(resolvContent), 0o644); err != nil {
			t.Fatal(err)
		}

		servers, needFallback = resolveDNSConfig(missingStd, prefixDir, "")
		if !needFallback {
			t.Fatal("expected needFallback=true")
		}
		want = []string{"1.0.0.1:53", "[2620:fe::fe]:53"}
		if !reflect.DeepEqual(servers, want) {
			t.Fatalf("got PREFIX resolv.conf servers %v, want %v", servers, want)
		}
	})

	t.Run("entries without port default to :53", func(t *testing.T) {
		dir := t.TempDir()
		missingStd := filepath.Join(dir, "missing-resolv.conf")

		servers, needFallback := resolveDNSConfig(missingStd, "", "1.1.1.1, ::1, [2001:4860:4860::8888], 8.8.4.4:5353")
		if !needFallback {
			t.Fatal("expected needFallback=true")
		}
		want := []string{"1.1.1.1:53", "[::1]:53", "[2001:4860:4860::8888]:53", "8.8.4.4:5353"}
		if !reflect.DeepEqual(servers, want) {
			t.Fatalf("got servers %v, want %v", servers, want)
		}
	})
}

func TestFallbackResolverDial(t *testing.T) {
	t.Run("first UDP server closed falls back to second active UDP server", func(t *testing.T) {
		pc1, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen pc1: %v", err)
		}
		addr1 := pc1.LocalAddr().String()
		_ = pc1.Close()

		pc2, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen pc2: %v", err)
		}
		defer pc2.Close()
		addr2 := pc2.LocalAddr().String()

		received := make(chan string, 1)
		go func() {
			buf := make([]byte, 512)
			n, raddr, rerr := pc2.ReadFrom(buf)
			if rerr != nil {
				return
			}
			received <- string(buf[:n])
			_, _ = pc2.WriteTo([]byte("pong"), raddr)
		}()

		res := newFallbackResolver([]string{addr1, addr2}, 3*time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		conn, err := res.Dial(ctx, "udp", "[::1]:53")
		if err != nil {
			t.Fatalf("Dial failed: %v", err)
		}
		defer conn.Close()

		if _, err := conn.Write([]byte("ping")); err != nil {
			t.Fatalf("Write failed: %v", err)
		}
		reply := make([]byte, 64)
		n, err := conn.Read(reply)
		if err != nil {
			t.Fatalf("Read failed: %v", err)
		}
		if string(reply[:n]) != "pong" {
			t.Fatalf("unexpected reply %q, want %q", string(reply[:n]), "pong")
		}

		select {
		case got := <-received:
			if got != "ping" {
				t.Fatalf("second server received %q, want %q", got, "ping")
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for second server packet")
		}

		if conn.RemoteAddr().String() != addr2 {
			t.Fatalf("RemoteAddr = %s, want %s", conn.RemoteAddr().String(), addr2)
		}
	})

	t.Run("first UDP server unresponsive falls back to second active UDP server", func(t *testing.T) {
		pc1, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen pc1: %v", err)
		}
		defer pc1.Close()
		addr1 := pc1.LocalAddr().String()
		go func() {
			buf := make([]byte, 512)
			for {
				if _, _, rerr := pc1.ReadFrom(buf); rerr != nil {
					return
				}
			}
		}()

		pc2, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen pc2: %v", err)
		}
		defer pc2.Close()
		addr2 := pc2.LocalAddr().String()
		go func() {
			buf := make([]byte, 512)
			n, raddr, rerr := pc2.ReadFrom(buf)
			if rerr != nil {
				return
			}
			_, _ = pc2.WriteTo(buf[:n], raddr)
		}()

		res := newFallbackResolver([]string{addr1, addr2}, 150*time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		conn, err := res.Dial(ctx, "udp", "[::1]:53")
		if err != nil {
			t.Fatalf("Dial failed: %v", err)
		}
		defer conn.Close()

		if _, err := conn.Write([]byte("hello")); err != nil {
			t.Fatalf("Write failed: %v", err)
		}
		reply := make([]byte, 64)
		n, err := conn.Read(reply)
		if err != nil {
			t.Fatalf("Read failed: %v", err)
		}
		if string(reply[:n]) != "hello" {
			t.Fatalf("unexpected reply %q, want %q", string(reply[:n]), "hello")
		}
		if conn.RemoteAddr().String() != addr2 {
			t.Fatalf("RemoteAddr = %s, want %s", conn.RemoteAddr().String(), addr2)
		}
	})

	t.Run("all servers failing Dial returns last error in order", func(t *testing.T) {
		errFirst := errors.New("dial first failed")
		errSecond := errors.New("dial second failed")
		var dialed []string

		res := newFallbackResolverWithDialer(
			[]string{"192.0.2.1:53", "192.0.2.2:53"},
			3*time.Second,
			func(_ context.Context, network, address string) (net.Conn, error) {
				if network != "udp" {
					return nil, fmt.Errorf("unexpected network %q", network)
				}
				dialed = append(dialed, address)
				if address == "192.0.2.1:53" {
					return nil, errFirst
				}
				return nil, errSecond
			},
		)

		_, err := res.Dial(context.Background(), "udp", "[::1]:53")
		if !errors.Is(err, errSecond) {
			t.Fatalf("expected last error %v, got %v", errSecond, err)
		}
		wantDialed := []string{"192.0.2.1:53", "192.0.2.2:53"}
		if !reflect.DeepEqual(dialed, wantDialed) {
			t.Fatalf("dial order = %v, want %v", dialed, wantDialed)
		}
	})
}

func TestUpdateHTTPClientLocalFakeDNSIntegration(t *testing.T) {
	dnsConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake DNS UDP socket: %v", err)
	}
	defer dnsConn.Close()
	dnsAddr := dnsConn.LocalAddr().String()

	var mu sync.Mutex
	var queriedNames []string
	done := make(chan struct{})
	defer close(done)

	go serveFakeDNSA(dnsConn, "api.example.test", net.IPv4(127, 0, 0, 1), func(name string) {
		mu.Lock()
		queriedNames = append(queriedNames, name)
		mu.Unlock()
	}, done)

	var seenHost string
	var seenUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHost = r.Host
		seenUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9"}`))
	}))
	defer srv.Close()

	parsedSrvURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse httptest URL: %v", err)
	}
	_, port, err := net.SplitHostPort(parsedSrvURL.Host)
	if err != nil {
		t.Fatalf("split httptest host/port: %v", err)
	}

	closedDNS, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen closed fake DNS UDP socket: %v", err)
	}
	closedDNSAddr := closedDNS.LocalAddr().String()
	_ = closedDNS.Close()

	missingResolv := filepath.Join(t.TempDir(), "missing-resolv.conf")
	t.Setenv("SONIK_DNS", closedDNSAddr+","+dnsAddr)
	servers, needFallback := resolveDNSConfig(missingResolv, "", os.Getenv("SONIK_DNS"))
	if !needFallback {
		t.Fatal("expected fallback resolver when resolv.conf is missing")
	}
	wantServers := []string{closedDNSAddr, dnsAddr}
	if !reflect.DeepEqual(servers, wantServers) {
		t.Fatalf("got servers %v, want %v", servers, wantServers)
	}

	client := newUpdateHTTPClient(newFallbackResolver(servers, defaultDNSTimeout))
	targetURL := fmt.Sprintf("http://api.example.test:%s/repos/Irithell/sonik/releases/latest", port)
	rel, err := fetchLatestRelease(client, targetURL)
	if err != nil {
		t.Fatalf("fetchLatestRelease via fake DNS failed: %v", err)
	}
	if rel.TagName != "v9.9.9" {
		t.Fatalf("TagName = %q, want %q", rel.TagName, "v9.9.9")
	}
	if seenUA != "sonik-updater" {
		t.Fatalf("User-Agent = %q, want %q", seenUA, "sonik-updater")
	}
	if seenHost != "api.example.test:"+port {
		t.Fatalf("Host = %q, want %q", seenHost, "api.example.test:"+port)
	}

	mu.Lock()
	defer mu.Unlock()
	foundQuery := false
	for _, q := range queriedNames {
		if strings.EqualFold(q, "api.example.test") {
			foundQuery = true
			break
		}
	}
	if !foundQuery {
		t.Fatalf("expected DNS query for api.example.test, got %v", queriedNames)
	}
}

func serveFakeDNSA(
	pc net.PacketConn,
	targetHost string,
	targetIP net.IP,
	onQuery func(name string),
	done <-chan struct{},
) {
	ip4 := targetIP.To4()
	if ip4 == nil {
		return
	}
	buf := make([]byte, 512)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			select {
			case <-done:
				return
			default:
				return
			}
		}
		resp, qname, ok := buildFakeDNSResponse(buf[:n], targetHost, ip4)
		if !ok {
			continue
		}
		if onQuery != nil {
			onQuery(qname)
		}
		_, _ = pc.WriteTo(resp, addr)
	}
}

func buildFakeDNSResponse(req []byte, targetHost string, ip4 net.IP) ([]byte, string, bool) {
	if len(req) < 12 {
		return nil, "", false
	}
	qdCount := binary.BigEndian.Uint16(req[4:6])
	if qdCount < 1 {
		return nil, "", false
	}

	pos := 12
	var labels []string
	for {
		if pos >= len(req) {
			return nil, "", false
		}
		l := int(req[pos])
		pos++
		if l == 0 {
			break
		}
		if l&0xC0 != 0 || pos+l > len(req) {
			return nil, "", false
		}
		labels = append(labels, string(req[pos:pos+l]))
		pos += l
	}
	if pos+4 > len(req) {
		return nil, "", false
	}
	qtype := binary.BigEndian.Uint16(req[pos : pos+2])
	qclass := binary.BigEndian.Uint16(req[pos+2 : pos+4])
	questionEnd := pos + 4
	qname := strings.Join(labels, ".")

	resp := make([]byte, 0, questionEnd+16)
	resp = append(resp, req[:questionEnd]...)
	// Standard query response (QR=1), preserve RD bit, RA=1, RCODE=0.
	resp[2] = 0x80 | (req[2] & 0x01)
	resp[3] = 0x80
	binary.BigEndian.PutUint16(resp[4:6], 1)
	binary.BigEndian.PutUint16(resp[6:8], 0)
	binary.BigEndian.PutUint16(resp[8:10], 0)
	binary.BigEndian.PutUint16(resp[10:12], 0)

	// Return an A record only for type A (1) class IN (1) matching targetHost;
	// answer other types (e.g. AAAA) with NOERROR and 0 answers so Go resolves cleanly.
	if qtype == 1 && qclass == 1 && strings.EqualFold(qname, targetHost) {
		binary.BigEndian.PutUint16(resp[6:8], 1)
		resp = append(resp,
			0xC0, 0x0C, // Pointer to QNAME at offset 12
			0x00, 0x01, // TYPE A
			0x00, 0x01, // CLASS IN
			0x00, 0x00, 0x00, 0x3C, // TTL 60s
			0x00, 0x04, // RDLENGTH 4
			ip4[0], ip4[1], ip4[2], ip4[3],
		)
	}
	return resp, qname, true
}
