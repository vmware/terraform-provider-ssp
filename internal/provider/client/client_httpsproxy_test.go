// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

//go:build unittest

package client

import (
	"context"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

// connectProxy returns a handler implementing HTTP CONNECT that always tunnels
// to target, regardless of the host the client asked for, and counts tunnels.
func connectProxy(target string, tunnels *int32) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
			return
		}
		up, err := net.Dial("tcp", target)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "no hijack", http.StatusInternalServerError)
			return
		}
		atomic.AddInt32(tunnels, 1)
		w.WriteHeader(http.StatusOK)
		conn, _, err := hj.Hijack()
		if err != nil {
			_ = up.Close()
			return
		}
		go func() {
			defer func() { _ = conn.Close() }()
			defer func() { _ = up.Close() }()
			_, _ = io.Copy(up, conn)
		}()
		defer func() { _ = conn.Close() }()
		defer func() { _ = up.Close() }()
		_, _ = io.Copy(conn, up)
	})
}

// The SSP host is HTTPS, so HTTPS_PROXY must tunnel it via CONNECT while still
// verifying the appliance certificate end to end (not the proxy's).
func TestClient_HTTPSThroughProxy(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{}`))
	}))
	defer target.Close()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: target.Certificate().Raw})
	// The httptest certificate is valid for example.com, which is not loopback,
	// so Go will not bypass the proxy for it.
	_, port, _ := net.SplitHostPort(target.Listener.Addr().String())
	host := "https://example.com:" + port

	var tunnels int32
	for name, mk := range map[string]func(http.Handler) *httptest.Server{
		"http proxy":  httptest.NewServer,
		"https proxy": httptest.NewTLSServer,
	} {
		t.Run(name, func(t *testing.T) {
			atomic.StoreInt32(&tunnels, 0)
			px := mk(connectProxy(target.Listener.Addr().String(), &tunnels))
			defer px.Close()
			pu, _ := url.Parse(px.URL)

			t.Setenv("HTTPS_PROXY", pu.String())
			t.Setenv("https_proxy", "")
			t.Setenv("ALL_PROXY", "")
			t.Setenv("all_proxy", "")
			t.Setenv("NO_PROXY", "")
			t.Setenv("no_proxy", "")

			c, err := NewClientWithCA(host, "u", "p", false, caPEM)
			if err != nil {
				t.Fatal(err)
			}
			// Drop the keep-alive connection first: httptest.Server.Close waits
			// for it, and it is held open through the CONNECT tunnel.
			defer c.httpClient.Transport.(*http.Transport).CloseIdleConnections()
			if name == "https proxy" {
				// Trust the proxy's own certificate for the proxy hop.
				c.httpClient.Transport.(*http.Transport).TLSClientConfig.RootCAs.AddCert(px.Certificate())
			}
			if _, err := c.Get(context.Background(), "/x", &struct{}{}); err != nil {
				t.Fatalf("request through %s failed: %v", name, err)
			}
			if got := atomic.LoadInt32(&tunnels); got != 1 {
				t.Fatalf("expected 1 CONNECT tunnel, got %d", got)
			}
		})
	}
}
