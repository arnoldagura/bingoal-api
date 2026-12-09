package handlers

import (
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	appleIssuer       = "https://appleid.apple.com"
	appleKeysURL      = "https://appleid.apple.com/auth/keys"
	appleKeysMaxBytes = 1 << 20
	appleClockLeeway  = 30 * time.Second

	appleKeysMinRefresh = time.Minute
)

// errAppleKeysUnavailable means Apple's key server could not be reached, so
// the token could not be checked either way.
var errAppleKeysUnavailable = errors.New("apple keys unavailable")

// appleClaims are the parts of an Apple identity token the server uses.
type appleClaims struct {
	Email         string `json:"email"`
	EmailVerified any    `json:"email_verified"` // Apple sends "true" or true
	jwt.RegisteredClaims
}

// verifiedEmail returns the email only when Apple says it is verified.
func (c *appleClaims) verifiedEmail() string {
	switch v := c.EmailVerified.(type) {
	case bool:
		if v {
			return c.Email
		}
	case string:
		if v == "true" {
			return c.Email
		}
	}
	return ""
}

// appleKeySet fetches Apple's public signing keys and caches them by key id.
type appleKeySet struct {
	url        string
	client     *http.Client
	minRefresh time.Duration // shortest gap between refetches once keys are cached

	mu        sync.RWMutex // guards keys and fetchedAt
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time

	fetchMu sync.Mutex // one fetch at a time
}

func newAppleKeySet(url string, client *http.Client, minRefresh time.Duration) *appleKeySet {
	return &appleKeySet{url: url, client: client, minRefresh: minRefresh}
}

var appleKeys atomic.Pointer[appleKeySet]

func init() {
	appleKeys.Store(newAppleKeySet(appleKeysURL, &http.Client{Timeout: 10 * time.Second}, appleKeysMinRefresh))
}

// SetAppleKeySource points Apple token checks at another key server and
// returns a function that restores the previous one. Tests use it.
func SetAppleKeySource(url string, client *http.Client) (restore func()) {
	return swapAppleKeys(newAppleKeySet(url, client, appleKeysMinRefresh))
}

// SetAppleKeyRefreshInterval changes how soon an unknown key id may trigger
// another fetch, and returns a function that restores it. Tests use it.
func SetAppleKeyRefreshInterval(d time.Duration) (restore func()) {
	current := appleKeys.Load()
	return swapAppleKeys(newAppleKeySet(current.url, current.client, d))
}

func swapAppleKeys(next *appleKeySet) (restore func()) {
	previous := appleKeys.Swap(next)
	return func() { appleKeys.Store(previous) }
}

func (s *appleKeySet) cached(kid string) (*rsa.PublicKey, bool, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, ok := s.keys[kid]
	return k, ok, s.fetchedAt
}

// key returns the key for kid. An unknown kid fetches Apple's keys again
// (Apple rotates them), but at most once per minRefresh, so tokens with
// made-up key ids cannot make the server call Apple on every request.
func (s *appleKeySet) key(kid string) (*rsa.PublicKey, error) {
	if k, ok, _ := s.cached(kid); ok {
		return k, nil
	}

	s.fetchMu.Lock()
	defer s.fetchMu.Unlock()

	k, ok, fetchedAt := s.cached(kid) // another request may have just fetched
	if ok {
		return k, nil
	}
	if !fetchedAt.IsZero() && time.Since(fetchedAt) < s.minRefresh {
		return nil, fmt.Errorf("unknown Apple key id %q", kid)
	}

	keys, err := s.fetch()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.keys, s.fetchedAt = keys, time.Now()
	s.mu.Unlock()

	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("unknown Apple key id %q", kid)
}

func (s *appleKeySet) fetch() (map[string]*rsa.PublicKey, error) {
	resp, err := s.client.Get(s.url)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errAppleKeysUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d", errAppleKeysUnavailable, resp.StatusCode)
	}

	var body struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, appleKeysMaxBytes)).Decode(&body); err != nil {
		return nil, fmt.Errorf("%w: decode: %v", errAppleKeysUnavailable, err)
	}

	keys := make(map[string]*rsa.PublicKey, len(body.Keys))
	for _, k := range body.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		pub, err := rsaPublicKey(k.N, k.E)
		if err != nil {
			log.Printf("Skipping unreadable Apple key %s: %v", k.Kid, err)
			continue
		}
		keys[k.Kid] = pub
	}
	return keys, nil
}

func rsaPublicKey(n, e string) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(n)
	if err != nil {
		return nil, fmt.Errorf("modulus: %w", err)
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(e)
	if err != nil {
		return nil, fmt.Errorf("exponent: %w", err)
	}
	exp := new(big.Int).SetBytes(eBytes)
	if !exp.IsInt64() || exp.Int64() < 3 || exp.Int64() > 1<<31-1 {
		return nil, errors.New("exponent out of range")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: int(exp.Int64())}, nil
}

// appleBundleIDs reads the allowed token audiences from APPLE_BUNDLE_IDS.
func appleBundleIDs() []string {
	var ids []string
	for _, id := range strings.Split(os.Getenv("APPLE_BUNDLE_IDS"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// verifyAppleIdentityToken checks the token's RS256 signature against Apple's
// keys, its issuer, expiry and subject, and that it was issued for one of our
// bundle ids. With no bundle ids configured every token is rejected.
func verifyAppleIdentityToken(raw string) (*appleClaims, error) {
	allowed := appleBundleIDs()
	if len(allowed) == 0 {
		return nil, errors.New("APPLE_BUNDLE_IDS is not set")
	}

	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(appleIssuer),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(appleClockLeeway),
	)
	keys := appleKeys.Load()
	claims := &appleClaims{}
	_, err := parser.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		if kid == "" {
			return nil, errors.New("token has no key id")
		}
		return keys.key(kid)
	})
	if err != nil {
		return nil, err
	}

	if claims.Subject == "" {
		return nil, errors.New("token has no subject")
	}
	if !audienceAllowed(claims.Audience, allowed) {
		return nil, fmt.Errorf("token audience %v is not one of ours", []string(claims.Audience))
	}
	return claims, nil
}

func audienceAllowed(aud jwt.ClaimStrings, allowed []string) bool {
	for _, a := range aud {
		for _, id := range allowed {
			if a == id {
				return true
			}
		}
	}
	return false
}
