// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

//go:build unittest

package client

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidateHost(t *testing.T) {
	for host, wantErr := range map[string]bool{
		"https://ssp.example.com": false,
		"ssp.example.com":         false,
		"http://127.0.0.1:8080":   true,
		"http://localhost":        true,
		"http://ssp.example.com":  true,
		"HTTP://10.0.0.5":         true,
	} {
		if err := ValidateHost(host); (err != nil) != wantErr {
			t.Errorf("ValidateHost(%q) err=%v, wantErr=%v", host, err, wantErr)
		}
	}
}

func TestNewClientWithCA_PinnedCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})

	// Unknown cert, no trust configured: must fail verification.
	c, _ := NewClientWithCA(srv.URL, "u", "p", false, nil)
	if _, err := c.Get(context.Background(), "/x", &struct{}{}); err == nil {
		t.Fatal("expected TLS verification failure without a CA certificate")
	} else if _, ok := err.(x509.UnknownAuthorityError); !ok && !containsCertErr(err.Error()) {
		t.Fatalf("expected a certificate error, got %v", err)
	}

	// Pinned cert: succeeds.
	c, err := NewClientWithCA(srv.URL, "u", "p", false, caPEM)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(context.Background(), "/x", &struct{}{}); err != nil {
		t.Fatalf("pinned certificate should verify: %v", err)
	}
}

func TestNewClientWithCA_Invalid(t *testing.T) {
	if _, err := NewClientWithCA("https://h", "u", "p", false, []byte("junk")); err == nil {
		t.Error("expected error for non-PEM CA")
	}
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if _, err := NewClientWithCA("https://h", "u", "p", true, caPEM); err == nil {
		t.Error("expected error combining insecure with CA")
	}
}

func containsCertErr(s string) bool {
	return len(s) > 0 && (contains(s, "x509") || contains(s, "certificate"))
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestNormalizeHost(t *testing.T) {
	for in, want := range map[string]string{
		"ssp.example.com":         "https://ssp.example.com",
		"https://ssp.example.com": "https://ssp.example.com",
		"":                        "",
	} {
		if got := NormalizeHost(in); got != want {
			t.Errorf("NormalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
}
