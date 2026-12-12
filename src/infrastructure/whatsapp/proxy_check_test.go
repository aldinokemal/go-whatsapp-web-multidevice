package whatsapp

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckProxyThroughHTTPProxy(t *testing.T) {
	var sawProxyAuth bool
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A forward proxy receives the absolute target URL.
		sawProxyAuth = r.Header.Get("Proxy-Authorization") != "" && strings.HasPrefix(r.RequestURI, "http://target.test/")
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(proxySrv.Close)

	old := proxyCheckTarget
	proxyCheckTarget = "http://target.test/"
	t.Cleanup(func() { proxyCheckTarget = old })

	proxyURL := strings.Replace(proxySrv.URL, "http://", "http://alice:s3cretpw@", 1)
	got := CheckProxy(context.Background(), proxyURL)
	if !got.Reachable || got.StatusCode != http.StatusNoContent || !sawProxyAuth {
		t.Fatalf("CheckProxy = %+v, proxy auth seen = %v", got, sawProxyAuth)
	}
}

func TestCheckProxyFailureHidesCredentials(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close() // nothing listens here any more

	for _, scheme := range []string{"http", "socks5"} {
		got := CheckProxy(context.Background(), scheme+"://alice:s3cretpw@"+addr)
		if got.Reachable || got.Error == "" {
			t.Fatalf("%s: CheckProxy = %+v, want unreachable", scheme, got)
		}
		if strings.Contains(got.Error, "s3cretpw") {
			t.Fatalf("%s: error leaks the password: %q", scheme, got.Error)
		}
	}
	if got := CheckProxy(context.Background(), "ftp://host"); got.Error == "" || got.Reachable {
		t.Fatalf("unsupported scheme = %+v", got)
	}
}

// The raw transport error can quote what answered on the probed port.
func TestCheckProxyFailureDoesNotEchoTheResponder(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte("SSH-2.0-OpenSSH_9.6 internal-secret-banner\r\n"))
			conn.Close()
		}
	}()
	got := CheckProxy(context.Background(), "http://"+listener.Addr().String())
	if got.Reachable || got.Error == "" || strings.Contains(got.Error, "internal-secret-banner") {
		t.Fatalf("CheckProxy = %+v, want a fixed reason without the banner", got)
	}
}

func TestCheckProxyRefusedReason(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	if got := CheckProxy(context.Background(), "http://"+addr); got.Error != "connection refused" {
		t.Fatalf("CheckProxy = %+v, want connection refused", got)
	}
}
