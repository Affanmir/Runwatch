package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
)

const testAudience = "/projects/123/global/backendServices/456"

func testIAPConfig(t *testing.T) dashboardAuth {
	t.Helper()
	for _, key := range []string{"ADMIN_PASSWORD", "ADMIN_PASSWORD_FILE", "METRICS_PASSWORD_FILE", "IAP_ADMIN_EMAILS"} {
		t.Setenv(key, "")
	}
	t.Setenv("CONTAINER", "true")
	t.Setenv("DASHBOARD_AUTH", "iap")
	t.Setenv("IAP_AUDIENCE", testAudience)
	t.Setenv("IAP_ADMIN_EMAILS", "Operator@example.org,second@example.org")
	path := t.TempDir() + "/metrics"
	if err := os.WriteFile(path, []byte("metrics-reader-test"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("METRICS_PASSWORD_FILE", path)
	addr, auth, err := serverConfig()
	if err != nil || addr != ":17891" || auth.verifier == nil || auth.password != "" {
		t.Fatal("bad IAP configuration", err)
	}
	return auth
}

func TestIAPConfig(t *testing.T) {
	_ = testIAPConfig(t)
	for _, tc := range []struct{ key, value string }{
		{"DASHBOARD_AUTH", "typo"}, {"DASHBOARD_AUTH", "basic"}, {"DASHBOARD_AUTH", ""},
		{"IAP_AUDIENCE", ""}, {"IAP_AUDIENCE", "/projects/123/global/backendServices/0"},
		{"IAP_AUDIENCE", "/projects/123/global/backendServices/*"},
		{"ADMIN_PASSWORD_FILE", "unexpected"}, {"ADMIN_PASSWORD", "unexpected-password"},
		{"METRICS_PASSWORD_FILE", "missing"}, {"IAP_ADMIN_EMAILS", "*@example.org"},
		{"IAP_ADMIN_EMAILS", "bad address"}, {"IAP_ADMIN_EMAILS", "a@example.org,"},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			if _, _, err := serverConfig(); err == nil {
				t.Error("invalid settings accepted")
			}
		})
	}
	t.Setenv("IAP_ADMIN_EMAILS", "")
	t.Setenv("METRICS_PASSWORD_FILE", "")
	if _, cfg, err := serverConfig(); err != nil || len(cfg.admins) > 0 {
		t.Fatal("expected a read-only configuration")
	}
}

func fixtureKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func assertion(t *testing.T, key *ecdsa.PrivateKey, kid string, fields map[string]any) string {
	t.Helper()
	now := time.Now().Unix()
	claims := map[string]any{
		"iss":   iapIssuer,
		"aud":   testAudience,
		"sub":   "accounts.google.com:1",
		"email": "viewer@example.org",
		"iat":   now - 5,
		"exp":   now + 590,
	}
	for k, v := range fields {
		claims[k] = v
	}
	data, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	opts := (&jose.SignerOptions{}).WithHeader("kid", kid)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key}, opts)
	if err != nil {
		t.Fatal(err)
	}
	message, err := signer.Sign(data)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := message.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestIAPAccess(t *testing.T) {
	auth := testIAPConfig(t)
	key := fixtureKey(t)
	next := fixtureKey(t)
	var hits atomic.Int32
	var rotated atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		active, kid := key, "first"
		if rotated.Load() {
			active, kid = next, "next"
		}
		_ = json.NewEncoder(w).
			Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &active.PublicKey, KeyID: kid, Use: "sig", Algorithm: "ES256"}}})
	}))
	defer srv.Close()
	auth.verifier = iapVerifier(testAudience, oidc.NewRemoteKeySet(t.Context(), srv.URL))
	protected := protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }), auth)
	viewer := assertion(t, key, "first", nil)
	admin := assertion(t, key, "first", map[string]any{"email": "operator@example.org"})
	for _, tc := range []struct {
		method, path, token, pass, role string
		status                          int
	}{
		{"GET", "/", viewer, "", "viewer", 200}, {"GET", "/assets/script.js", viewer, "", "viewer", 200},
		{"GET", "/api/dashboard", viewer, "", "viewer", 200},
		{"GET", "/api/trends?hours=336", viewer, "", "viewer", 200},
		{"POST", "/api/trends", viewer, "", "viewer", 403},
		{"GET", "/api/trends", "", "metrics-reader-test", "", 403},
		{"GET", "/api/alerts", viewer, "", "viewer", 403},
		{"POST", "/api/rules", viewer, "", "viewer", 403},
		{"DELETE", "/api/destinations/1", viewer, "", "viewer", 403},
		{"GET", "/api/alerts", admin, "", "admin", 200}, {"POST", "/api/rules", admin, "", "admin", 200},
		{"GET", "/metrics", admin, "", "", 403}, {"GET", "/metrics", "", "metrics-reader-test", "", 200},
		{"GET", "/api/dashboard", "", "metrics-reader-test", "", 403},
		{"GET", "/", "", "", "", 403}, {"GET", "/readyz", "", "", "", 200}, {"GET", "/livez", "", "", "", 200},
	} {
		r := httptest.NewRequest(tc.method, "https://example.org"+tc.path, nil)
		if tc.token != "" {
			r.Header.Set(iapHeader, tc.token)
		}
		if tc.pass != "" {
			r.SetBasicAuth("reader", tc.pass)
		}
		r.Header.Set("X-Goog-Authenticated-User-Email", "operator@example.org")
		r.Header.Set("X-Runwatch", "1")
		w := httptest.NewRecorder()
		protected.ServeHTTP(w, r)
		if tc.status == http.StatusForbidden && w.Body.Len() == 0 {
			t.Errorf("missing access guidance for %s", tc.path)
		}
		if w.Code != tc.status || w.Header().Get(roleHeader) != tc.role || w.Header().Get("WWW-Authenticate") != "" {
			t.Errorf("%s %s: status %d, role %q", tc.method, tc.path, w.Code, w.Header().Get(roleHeader))
		}
	}
	if hits.Load() != 1 {
		t.Errorf("expected cached public keys, got %d requests", hits.Load())
	}
	req := httptest.NewRequest("POST", "https://example.org/api/rules", nil)
	req.Header.Set(iapHeader, admin)
	req.Header.Set("X-Runwatch", "1")
	req.Header.Set("Origin", "https://different.invalid")
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatal("cross-origin change allowed")
	}
	rotated.Store(true)
	req.Header.Set(iapHeader, assertion(t, next, "next", nil))
	if _, ok := auth.identity(req); !ok || hits.Load() != 2 {
		t.Fatal("rotated key was not loaded")
	}
}

func TestIAPInvalidIdentity(t *testing.T) {
	auth := testIAPConfig(t)
	key := fixtureKey(t)
	auth.verifier = iapVerifier(testAudience, &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&key.PublicKey}})
	now := time.Now().Unix()
	bad := []string{"invalid", assertion(t, fixtureKey(t), "first", nil), assertion(t, key, "", nil)}
	for _, fields := range []map[string]any{
		{"email": ""}, {"sub": ""}, {"iss": "https://example.org"}, {"aud": "other"}, {"aud": []string{testAudience, "other"}},
		{"exp": now - 2}, {"iat": now + 80}, {"iat": now - 700}, {"iat": nil}, {"exp": now, "iat": now + 5},
	} {
		bad = append(bad, assertion(t, key, "first", fields))
	}
	for i, v := range bad {
		r := httptest.NewRequest("GET", "https://example.org/", nil)
		r.Header.Set(iapHeader, v)
		if _, ok := auth.identity(r); ok {
			t.Errorf("accepted invalid identity %d", i)
		}
	}
	r := httptest.NewRequest("GET", "https://example.org/", nil)
	r.Header.Add(iapHeader, assertion(t, key, "first", nil))
	r.Header.Add(iapHeader, assertion(t, key, "first", nil))
	if _, ok := auth.identity(r); ok {
		t.Fatal("accepted multiple assertions")
	}
}
