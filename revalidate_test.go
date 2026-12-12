package cms

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const webhookSecret = "whsec-for-tests"

func TestRevalidateHandler(t *testing.T) {
	body := []byte(`{"collection":"projects","id":12,"operation":"update"}`)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	signed := Sign([]byte(webhookSecret), body, now)

	tests := []struct {
		name       string
		method     string
		secret     string // the site's configured secret
		header     string
		body       []byte
		wantStatus int
		wantStale  bool
	}{
		{name: "signed", method: "POST", secret: webhookSecret, header: signed, body: body, wantStatus: 204, wantStale: true},
		{name: "signed, secret with stray whitespace in config", method: "POST", secret: " " + webhookSecret + "\n", header: signed, body: body, wantStatus: 204, wantStale: true},
		{name: "unsigned", method: "POST", secret: webhookSecret, body: body, wantStatus: 401},
		{name: "other secret", method: "POST", secret: webhookSecret, header: Sign([]byte("nope"), body, now), body: body, wantStatus: 401},
		{name: "body changed after signing", method: "POST", secret: webhookSecret, header: signed, body: []byte(`{"collection":"tenants"}`), wantStatus: 401},
		{name: "replayed after 6 minutes", method: "POST", secret: webhookSecret, header: Sign([]byte(webhookSecret), body, now.Add(-6*time.Minute)), body: body, wantStatus: 401},
		{name: "from the future", method: "POST", secret: webhookSecret, header: Sign([]byte(webhookSecret), body, now.Add(6*time.Minute)), body: body, wantStatus: 401},
		{name: "malformed", method: "POST", secret: webhookSecret, header: "t=abc,v1=zz", body: body, wantStatus: 401},
		{name: "no secret configured", method: "POST", secret: "", header: Sign(nil, body, now), body: body, wantStatus: 401},
		{name: "GET", method: "GET", secret: webhookSecret, header: signed, wantStatus: 405},
		{name: "oversized", method: "POST", secret: webhookSecret, header: signed, body: bytes.Repeat([]byte("x"), maxRevalidateBody+1), wantStatus: 413},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSetup(t)
			s.clock.now = now
			c := s.client(t)
			mustHaveProjects(t, c) // fresh cache

			req := httptest.NewRequestWithContext(t.Context(), tt.method, "/_cms/revalidate", bytes.NewReader(tt.body))
			if tt.header != "" {
				req.Header.Set(SignatureHeader, tt.header)
			}
			rec := httptest.NewRecorder()
			c.RevalidateHandler(tt.secret).ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if _, stale := c.projects.snapshot(now); stale != tt.wantStale {
				t.Errorf("cache stale = %v, want %v", stale, tt.wantStale)
			}
			// A refused request learns nothing about why.
			if rec.Code == http.StatusUnauthorized && strings.TrimSpace(rec.Body.String()) != "unauthorized" {
				t.Errorf("401 body = %q, want just unauthorized", rec.Body.String())
			}
		})
	}
}

func TestVerifyErrors(t *testing.T) {
	err := Verify([]byte("s"), "", nil, time.Now())
	if !errors.Is(err, errBadSignature) {
		t.Errorf("Verify(no header) = %v, want errBadSignature", err)
	}
}

// TestSignVector pins the signature format. flintcraft-cms checks the same
// vector in tests/int/webhook.int.spec.ts, so the two sides can't drift.
func TestSignVector(t *testing.T) {
	got := Sign([]byte("test-webhook-secret"), []byte(`{"tenant":"acme-roofing"}`), time.Unix(1765000000, 0))
	want := "t=1765000000,v1=afcdc003a0eed92ab5c79fd5ff9b8f6525dae5a8faef895ee7ed9bf094dd934e"
	if got != want {
		t.Errorf("Sign(test vector) = %q, want %q", got, want)
	}
}
