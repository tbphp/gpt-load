// Package httpsproxytest provides a local TLS CONNECT proxy for transport tests.
package httpsproxytest

import (
	"crypto/x509"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sync/atomic"
	"testing"
	"time"
)

type Proxy struct {
	*httptest.Server
	Connects atomic.Int32
}

func New(t *testing.T, target string, auth *url.Userinfo) *Proxy {
	t.Helper()
	upstream, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &Proxy{}
	fixture.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.Method != http.MethodConnect || r.Host != upstream.Host {
			t.Error("expected CONNECT over TLS to the test upstream")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var want string
		if auth != nil {
			password, _ := auth.Password()
			request := http.Request{Header: make(http.Header)}
			request.SetBasicAuth(auth.Username(), password)
			want = request.Header.Get("Authorization")
		}
		if r.Header.Get("Proxy-Authorization") != want {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		fixture.Connects.Add(1)
		upstreamConn, err := net.DialTimeout("tcp", upstream.Host, time.Second)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer upstreamConn.Close()
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
		if rw.Flush() != nil {
			return
		}
		copied := make(chan struct{})
		go func() {
			defer close(copied)
			_, _ = io.Copy(upstreamConn, rw)
			_ = upstreamConn.Close()
		}()
		_, _ = io.Copy(conn, upstreamConn)
		_ = conn.Close()
		<-copied
	}))
	fixture.Config.ErrorLog = log.New(io.Discard, "", 0)
	fixture.StartTLS()
	t.Cleanup(fixture.Close)
	return fixture
}

// Isolated runs the test in a subprocess since Go's fallback roots can only be set once.
func Isolated(t *testing.T) bool {
	t.Helper()
	const key = "GPT_LOAD_TEST_HTTPS_PROXY_ROOTS"
	if os.Getenv(key) == t.Name() {
		return true
	}
	command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+regexp.QuoteMeta(t.Name())+"$")
	command.Env = append(os.Environ(), key+"="+t.Name(), "GODEBUG=x509usefallbackroots=1")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("TLS proxy test subprocess: %v\n%s", err, output)
	}
	return false
}

func Trust(servers ...*httptest.Server) {
	roots := x509.NewCertPool()
	for _, server := range servers {
		roots.AddCert(server.Certificate())
	}
	x509.SetFallbackRoots(roots)
}
