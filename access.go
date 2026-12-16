package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Delegate authentication to the local GitHub CLI. Never export its token.
func (c *client) gh(ctx context.Context, path string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	command := exec.CommandContext(
		ctx,
		"gh",
		"api",
		"--hostname",
		"github.com",
		"--method",
		"GET",
		"--include",
		strings.TrimPrefix(c.base, "https://api.github.com")+path,
	)
	data, err := command.Output()
	if err != nil {
		if stopAfterCLIError(data, err) {
			c.remaining = 0
		}
		return errors.New("GitHub CLI read failed")
	}
	headers, body, ok := bytes.Cut(data, []byte("\r\n\r\n"))
	if !ok {
		headers, body, ok = bytes.Cut(data, []byte("\n\n"))
	}
	if !ok {
		return errors.New("missing GitHub CLI headers")
	}
	for h := range strings.SplitSeq(string(headers), "\n") {
		name, v, _ := strings.Cut(h, ":")
		if strings.EqualFold(name, "x-ratelimit-remaining") {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				continue
			}
			c.quota = n
			if c.quota < 100 {
				c.remaining = 0
				return errors.New("GitHub API quota reserve reached")
			}
		}
	}
	if json.Unmarshal(body, out) != nil {
		return errors.New("invalid GitHub CLI payload")
	}
	return nil
}

// A response confined to one resource (e.g. 404 or 422) should not prevent
// other runs from being collected. No HTTP response indicates a CLI or transport failure.
func stopAfterCLIError(data []byte, err error) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return true
	}
	// gh api --include writes the HTTP status line to stdout, but on some
	// errors only stderr includes a status in the form "(HTTP 404)".
	first, _, _ := bytes.Cut(data, []byte("\n"))
	fields := bytes.Fields(first)
	if len(fields) >= 2 && bytes.HasPrefix(fields[0], []byte("HTTP/")) {
		if code, parseErr := strconv.Atoi(string(fields[1])); parseErr == nil {
			return stopOnStatus(code)
		}
	}
	match := regexp.MustCompile(`HTTP ([1-5][0-9]{2})\b`).FindSubmatch(exit.Stderr)
	if len(match) == 0 {
		return true
	}
	code, _ := strconv.Atoi(string(match[1]))
	return stopOnStatus(code)
}

func fileValue(name string) string {
	path := os.Getenv(name)
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func appToken(ctx context.Context, repos []string) (string, error) {
	invalid := errors.New("GitHub App authentication failed")
	id, installation := os.Getenv("GITHUB_APP_ID"), os.Getenv("GITHUB_INSTALLATION_ID")
	numeric := regexp.MustCompile(`^[0-9]+$`)
	if !numeric.MatchString(id) || !numeric.MatchString(installation) {
		return "", invalid
	}
	block, _ := pem.Decode([]byte(fileValue("GITHUB_APP_KEY_FILE")))
	if block == nil {
		return "", invalid
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		parsed, _ := x509.ParsePKCS8PrivateKey(block.Bytes)
		var ok bool
		key, ok = parsed.(*rsa.PrivateKey)
		if !ok {
			return "", invalid
		}
	}
	now := time.Now().Unix()
	encode := base64.RawURLEncoding.EncodeToString
	payload := encode(
		[]byte(`{"alg":"RS256","typ":"JWT"}`),
	) + "." + encode(
		fmt.Appendf(nil, `{"iat":%d,"exp":%d,"iss":"%s"}`, now-60, now+480, id),
	)
	digest := sha256.Sum256([]byte(payload))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", invalid
	}
	var names []string
	for _, repo := range repos {
		names = append(names, strings.Split(repo, "/")[1])
	}
	body, _ := json.Marshal(map[string]any{"repositories": names, "permissions": map[string]string{"actions": "read"}})
	req, _ := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		"https://api.github.com/app/installations/"+installation+"/access_tokens",
		bytes.NewReader(body),
	)
	req.Header.Set("Authorization", "Bearer "+payload+"."+encode(sig))
	req.Header.Set("Content-Type", "application/json")
	resp, err := githubHTTPClient().Do(req)
	if err != nil {
		return "", invalid
	}
	defer resp.Body.Close()
	var answer struct {
		Token string `json:"token"`
	}
	if resp.StatusCode != http.StatusCreated || json.NewDecoder(resp.Body).Decode(&answer) != nil ||
		answer.Token == "" {
		return "", invalid
	}
	return answer.Token, nil
}
