package main

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

const (
	iapIssuer  = "https://cloud.google.com/iap"
	iapKeys    = "https://www.gstatic.com/iap/verify/public_key-jwk"
	iapHeader  = "X-Goog-IAP-JWT-Assertion"
	roleHeader = "X-Runwatch-Role"
)

var backendAudience = regexp.MustCompile(`^/projects/[1-9][0-9]*/global/backendServices/[1-9][0-9]*$`)

type dashboardAuth struct {
	password string
	reader   string
	verifier *oidc.IDTokenVerifier
	admins   map[string]bool
}

func iapConfig(reader string) (dashboardAuth, error) {
	audience := os.Getenv("IAP_AUDIENCE")
	if !backendAudience.MatchString(audience) {
		return dashboardAuth{}, errors.New("IAP_AUDIENCE must identify a numeric global backend service")
	}
	if os.Getenv("ADMIN_PASSWORD_FILE") != "" || os.Getenv("ADMIN_PASSWORD") != "" {
		return dashboardAuth{}, errors.New("remove Basic admin credentials in IAP mode")
	}
	if os.Getenv("METRICS_PASSWORD_FILE") != "" && len(reader) < 16 {
		return dashboardAuth{}, errors.New("metrics password must be at least 16 characters")
	}
	admins := make(map[string]bool)
	if list := os.Getenv("IAP_ADMIN_EMAILS"); list != "" {
		for _, raw := range strings.Split(list, ",") {
			addr := strings.ToLower(strings.TrimSpace(raw))
			parsed, err := mail.ParseAddress(addr)
			if err != nil || parsed.Address != addr || strings.Contains(addr, "*") {
				return dashboardAuth{}, errors.New("IAP_ADMIN_EMAILS requires exact email addresses")
			}
			admins[addr] = true
		}
	}
	client := &http.Client{Timeout: 5 * time.Second}
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), client), iapKeys)
	return dashboardAuth{verifier: iapVerifier(audience, keys), reader: reader, admins: admins}, nil
}

func iapVerifier(audience string, keys oidc.KeySet) *oidc.IDTokenVerifier {
	return oidc.NewVerifier(iapIssuer, keys, &oidc.Config{
		ClientID: audience, SupportedSigningAlgs: []string{oidc.ES256},
	})
}

// Require a key ID even when the key set could try every key. Only use identity
// claims after the verifier checks the signature, issuer, audience and expiry.
func (auth dashboardAuth) identity(r *http.Request) (string, bool) {
	values := r.Header.Values(iapHeader)
	if len(values) != 1 || len(values[0]) > 16384 {
		return "", false
	}
	header, _, ok := strings.Cut(values[0], ".")
	encoded, err := base64.RawURLEncoding.DecodeString(header)
	var metadata struct {
		KeyID string `json:"kid"`
	}
	if !ok || err != nil || json.Unmarshal(encoded, &metadata) != nil || metadata.KeyID == "" {
		return "", false
	}
	token, err := auth.verifier.Verify(r.Context(), values[0])
	if err != nil || token.Subject == "" || token.IssuedAt.IsZero() ||
		token.IssuedAt.After(time.Now().Add(30*time.Second)) ||
		!token.Expiry.After(token.IssuedAt) || token.Expiry.Sub(token.IssuedAt) > 11*time.Minute {
		return "", false
	}
	// IAP issues a single string audience, not a list of clients.
	var claims struct {
		Audience string `json:"aud"`
		Email    string `json:"email"`
	}
	if token.Claims(&claims) != nil || claims.Email == "" {
		return "", false
	}
	return strings.ToLower(claims.Email), true
}

func (auth dashboardAuth) allowIAP(w http.ResponseWriter, r *http.Request) bool {
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	if r.URL.Path == "/metrics" {
		_, pass, ok := r.BasicAuth()
		return read && ok && len(auth.reader) >= 16 &&
			subtle.ConstantTimeCompare([]byte(pass), []byte(auth.reader)) == 1
	}
	email, ok := auth.identity(r)
	if !ok {
		return false
	}
	if auth.admins[email] {
		w.Header().Set(roleHeader, "admin")
		return true
	}
	w.Header().Set(roleHeader, "viewer")
	return read &&
		(r.URL.Path == "/" || r.URL.Path == "/api/dashboard" || r.URL.Path == "/api/trends" || strings.HasPrefix(r.URL.Path, "/assets/"))
}
