package gdrive

import (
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
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type ServiceAccountKey struct {
	Type        string `json:"type"`
	ProjectID   string `json:"project_id"`
	PrivateKey  string `json:"private_key"`
	ClientEmail string `json:"client_email"`
	TokenURI    string `json:"token_uri"`
}

type TokenProvider struct {
	key        ServiceAccountKey
	privKey    *rsa.PrivateKey
	httpClient *http.Client
	scope      string

	mu          sync.Mutex
	accessToken string
	expiry      time.Time
	inflight    *tokenCall
}

type tokenCall struct {
	done  chan struct{}
	token string
	err   error
}

func NewTokenProviderFromFile(path string, httpClient *http.Client) (*TokenProvider, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read service account file: %w", err)
	}
	return NewTokenProviderFromJSON(b, httpClient)
}

func NewTokenProviderFromJSON(data []byte, httpClient *http.Client) (*TokenProvider, error) {
	var key ServiceAccountKey
	if err := json.Unmarshal(data, &key); err != nil {
		return nil, fmt.Errorf("parse service account json: %w", err)
	}
	if key.ClientEmail == "" || key.PrivateKey == "" {
		return nil, errors.New("service account json missing client_email or private_key")
	}
	if key.TokenURI == "" {
		key.TokenURI = "https://oauth2.googleapis.com/token"
	}

	block, _ := pem.Decode([]byte(key.PrivateKey))
	if block == nil {
		return nil, errors.New("invalid private_key PEM block")
	}
	var rsaKey *rsa.PrivateKey
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		var ok bool
		rsaKey, ok = k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("private_key is not RSA")
		}
	} else if k, err2 := x509.ParsePKCS1PrivateKey(block.Bytes); err2 == nil {
		rsaKey = k
	} else {
		return nil, fmt.Errorf("parse private key: %w", err)
	}

	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}

	return &TokenProvider{
		key:        key,
		privKey:    rsaKey,
		httpClient: httpClient,
		scope:      "https://www.googleapis.com/auth/drive.readonly",
	}, nil
}

func (tp *TokenProvider) ClientEmail() string {
	return tp.key.ClientEmail
}

func (tp *TokenProvider) SetScope(scope string) {
	tp.mu.Lock()
	tp.scope = scope
	tp.inflight = nil
	tp.accessToken = ""
	tp.mu.Unlock()
}

func (tp *TokenProvider) Token(ctx context.Context) (string, error) {
	tp.mu.Lock()
	if tp.accessToken != "" && time.Now().Add(3*time.Minute).Before(tp.expiry) {
		tok := tp.accessToken
		tp.mu.Unlock()
		return tok, nil
	}
	if tp.inflight != nil {
		call := tp.inflight
		tp.mu.Unlock()
		select {
		case <-call.done:
			return call.token, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	call := &tokenCall{done: make(chan struct{})}
	tp.inflight = call
	scope := tp.scope
	tp.mu.Unlock()

	// Use a detached bounded context so one caller canceling doesn't fail coalesced waiters
	reqCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	tok, exp, err := tp.fetchToken(reqCtx, scope)
	cancel()

	tp.mu.Lock()
	if err == nil && scope == tp.scope && tp.inflight == call {
		tp.accessToken = tok
		tp.expiry = exp
	}
	call.token = tok
	call.err = err
	if tp.inflight == call {
		tp.inflight = nil
	}
	close(call.done)
	tp.mu.Unlock()

	return tok, err
}

func (tp *TokenProvider) fetchToken(ctx context.Context, scope string) (string, time.Time, error) {
	assertion, err := tp.signJWT(scope)
	if err != nil {
		return "", time.Time{}, err
	}

	form := url.Values{}
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
	form.Set("assertion", assertion)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tp.key.TokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := tp.httpClient.Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("token request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", time.Time{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return "", time.Time{}, fmt.Errorf("google oauth error (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var tokenResp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return "", time.Time{}, fmt.Errorf("decode token response: %w", err)
	}
	if tokenResp.AccessToken == "" {
		return "", time.Time{}, errors.New("empty access_token returned by google")
	}

	exp := time.Now().Add(time.Duration(tokenResp.ExpiresIn) * time.Second)
	return tokenResp.AccessToken, exp, nil
}

func (tp *TokenProvider) signJWT(scope string) (string, error) {
	now := time.Now().Unix()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))

	claimsObj := map[string]any{
		"iss":   tp.key.ClientEmail,
		"scope": scope,
		"aud":   tp.key.TokenURI,
		"iat":   now,
		"exp":   now + 3600,
	}
	claimsBytes, err := json.Marshal(claimsObj)
	if err != nil {
		return "", err
	}
	claims := base64.RawURLEncoding.EncodeToString(claimsBytes)
	signingInput := header + "." + claims

	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, tp.privKey, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("sign jwt: %w", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (tp *TokenProvider) Invalidate(badToken string) {
	tp.mu.Lock()
	defer tp.mu.Unlock()
	if tp.accessToken == badToken {
		tp.accessToken = ""
	}
}
