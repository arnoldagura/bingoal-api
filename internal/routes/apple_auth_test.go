package routes_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/handlers"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/golang-jwt/jwt/v5"
)

const (
	testBundleID = "com.bingoals.bingoalsMobile"
	testKid      = "test-kid"
	appleIssuer  = "https://appleid.apple.com"
)

var (
	appleKeyOnce sync.Once
	appleKey     *rsa.PrivateKey
	otherKey     *rsa.PrivateKey
)

// testAppleKeys returns the key the stub key server publishes and a second
// key it does not know about.
func testAppleKeys(t *testing.T) (*rsa.PrivateKey, *rsa.PrivateKey) {
	t.Helper()
	appleKeyOnce.Do(func() {
		var err error
		if appleKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		if otherKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
	})
	return appleKey, otherKey
}

// stubAppleKeyServer serves the test key the way appleid.apple.com/auth/keys
// does and points the handlers at it for the rest of the test.
func stubAppleKeyServer(t *testing.T) {
	t.Helper()
	key, _ := testAppleKeys(t)
	jwks := map[string]any{"keys": []map[string]string{{
		"kty": "RSA",
		"kid": testKid,
		"use": "sig",
		"alg": "RS256",
		"n":   base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(handlers.SetAppleKeySource(srv.URL, srv.Client()))
	t.Setenv("APPLE_BUNDLE_IDS", "com.example.other, "+testBundleID)
}

type appleToken struct {
	kid    string
	key    *rsa.PrivateKey
	method jwt.SigningMethod
	claims jwt.MapClaims
}

func validAppleToken(t *testing.T, sub, email string) appleToken {
	key, _ := testAppleKeys(t)
	return appleToken{
		kid:    testKid,
		key:    key,
		method: jwt.SigningMethodRS256,
		claims: jwt.MapClaims{
			"iss":            appleIssuer,
			"aud":            testBundleID,
			"sub":            sub,
			"email":          email,
			"email_verified": "true",
			"iat":            time.Now().Unix(),
			"exp":            time.Now().Add(10 * time.Minute).Unix(),
		},
	}
}

func (tok appleToken) sign(t *testing.T) string {
	t.Helper()
	token := jwt.NewWithClaims(tok.method, tok.claims)
	token.Header["kid"] = tok.kid
	signed, err := token.SignedString(tok.key)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return signed
}

func (a *testAPI) appleLogin(body any) (int, map[string]any) {
	a.t.Helper()
	payload, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/auth/apple", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	res, err := a.app.Test(req, 5000)
	if err != nil {
		a.t.Fatalf("apple login: %v", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

func userIn(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	if tok, _ := body["token"].(string); tok == "" {
		t.Fatalf("no token in response: %v", body)
	}
	user, ok := body["user"].(map[string]any)
	if !ok {
		t.Fatalf("no user in response: %v", body)
	}
	return user
}

func TestAppleLoginCreatesUser(t *testing.T) {
	api := newTestAPI(t)
	stubAppleKeyServer(t)

	tok := validAppleToken(t, "apple-sub-1", "jo@privaterelay.appleid.com").sign(t)
	status, body := api.appleLogin(map[string]any{"identityToken": tok, "name": "Jo Doe"})
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %v", status, body)
	}
	user := userIn(t, body)
	if user["email"] != "jo@privaterelay.appleid.com" || user["name"] != "Jo Doe" || user["authProvider"] != "apple" {
		t.Fatalf("unexpected user: %v", user)
	}
	if _, leaked := user["appleSub"]; leaked {
		t.Fatalf("appleSub should not be in the response: %v", user)
	}

	var saved models.User
	if err := database.DB.Where("email = ?", "jo@privaterelay.appleid.com").First(&saved).Error; err != nil {
		t.Fatalf("load user: %v", err)
	}
	if saved.AppleSub == nil || *saved.AppleSub != "apple-sub-1" {
		t.Fatalf("AppleSub = %v, want apple-sub-1", saved.AppleSub)
	}
}

func TestAppleLoginNameFallsBackToEmail(t *testing.T) {
	api := newTestAPI(t)
	stubAppleKeyServer(t)

	tok := validAppleToken(t, "apple-sub-2", "sam@example.com").sign(t)
	status, body := api.appleLogin(map[string]any{"identityToken": tok})
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %v", status, body)
	}
	if name := userIn(t, body)["name"]; name != "sam" {
		t.Fatalf("name = %v, want sam", name)
	}
}

func TestAppleLoginSecondTimeFindsSameUser(t *testing.T) {
	api := newTestAPI(t)
	stubAppleKeyServer(t)

	first := validAppleToken(t, "apple-sub-3", "lee@example.com").sign(t)
	status, body := api.appleLogin(map[string]any{"identityToken": first, "name": "Lee"})
	if status != http.StatusOK {
		t.Fatalf("first login: %d %v", status, body)
	}
	firstID := userIn(t, body)["id"]

	// Later sign-ins carry no name and may carry no email; the sub is enough.
	again := validAppleToken(t, "apple-sub-3", "")
	delete(again.claims, "email")
	delete(again.claims, "email_verified")
	status, body = api.appleLogin(map[string]any{"identityToken": again.sign(t)})
	if status != http.StatusOK {
		t.Fatalf("second login: %d %v", status, body)
	}
	user := userIn(t, body)
	if user["id"] != firstID || user["name"] != "Lee" {
		t.Fatalf("second login returned %v, want user %v named Lee", user, firstID)
	}

	var count int64
	database.DB.Model(&models.User{}).Count(&count)
	if count != 1 {
		t.Fatalf("users = %d, want 1", count)
	}
}

func TestAppleLoginLinksExistingEmailAccount(t *testing.T) {
	api := newTestAPI(t)
	stubAppleKeyServer(t)
	existing := api.user("kim") // kim@example.com, signed up with email

	tok := validAppleToken(t, "apple-sub-4", "kim@example.com").sign(t)
	status, body := api.appleLogin(map[string]any{"identityToken": tok, "name": "Someone Else"})
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %v", status, body)
	}
	user := userIn(t, body)
	if user["id"] != existing.id.String() || user["name"] != "kim" {
		t.Fatalf("got %v, want existing user %s unchanged", user, existing.id)
	}

	var saved models.User
	if err := database.DB.First(&saved, "id = ?", existing.id).Error; err != nil {
		t.Fatalf("load user: %v", err)
	}
	if saved.AppleSub == nil || *saved.AppleSub != "apple-sub-4" {
		t.Fatalf("AppleSub = %v, want apple-sub-4", saved.AppleSub)
	}
	if saved.AuthProvider != "email" {
		t.Fatalf("AuthProvider = %q, want email kept", saved.AuthProvider)
	}
}

func TestAppleLoginRejectsBadTokens(t *testing.T) {
	_, unknownKey := testAppleKeys(t)
	cases := []struct {
		name   string
		mutate func(*appleToken)
	}{
		{"wrong audience", func(tok *appleToken) { tok.claims["aud"] = "com.someone.else" }},
		{"wrong issuer", func(tok *appleToken) { tok.claims["iss"] = "https://evil.example.com" }},
		{"expired", func(tok *appleToken) { tok.claims["exp"] = time.Now().Add(-time.Minute).Unix() }},
		{"no expiry", func(tok *appleToken) { delete(tok.claims, "exp") }},
		{"no subject", func(tok *appleToken) { delete(tok.claims, "sub") }},
		{"unknown kid", func(tok *appleToken) { tok.kid = "not-a-real-kid" }},
		{"bad signature", func(tok *appleToken) { tok.key = unknownKey }},
		{"HS256 instead of RS256", func(tok *appleToken) { tok.method = jwt.SigningMethodHS256 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestAPI(t)
			stubAppleKeyServer(t)
			tok := validAppleToken(t, "apple-sub-bad", "bad@example.com")
			tc.mutate(&tok)

			var signed string
			if tok.method == jwt.SigningMethodHS256 {
				token := jwt.NewWithClaims(tok.method, tok.claims)
				token.Header["kid"] = tok.kid
				signed, _ = token.SignedString([]byte("guessable"))
			} else {
				signed = tok.sign(t)
			}

			status, body := api.appleLogin(map[string]any{"identityToken": signed})
			if status != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401; body = %v", status, body)
			}
			var count int64
			database.DB.Model(&models.User{}).Count(&count)
			if count != 0 {
				t.Fatalf("a user was created from a rejected token")
			}
		})
	}
}

func TestAppleLoginRejectsEverythingWithoutBundleIDs(t *testing.T) {
	api := newTestAPI(t)
	stubAppleKeyServer(t)
	t.Setenv("APPLE_BUNDLE_IDS", "")

	tok := validAppleToken(t, "apple-sub-5", "nobody@example.com").sign(t)
	status, body := api.appleLogin(map[string]any{"identityToken": tok})
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401; body = %v", status, body)
	}
}

func TestAppleLoginRefetchesKeysOnceForNewKid(t *testing.T) {
	api := newTestAPI(t)
	key, _ := testAppleKeys(t)

	// The first fetch knows only an old key; Apple then rotates to testKid.
	var mu sync.Mutex
	fetches := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		fetches++
		kid := "old-kid"
		if fetches > 1 {
			kid = testKid
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": kid, "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(handlers.SetAppleKeySource(srv.URL, srv.Client()))
	t.Cleanup(handlers.SetAppleKeyRefreshInterval(0))
	t.Setenv("APPLE_BUNDLE_IDS", testBundleID)

	old := validAppleToken(t, "apple-sub-6", "rot@example.com")
	old.kid = "old-kid"
	if status, body := api.appleLogin(map[string]any{"identityToken": old.sign(t)}); status != http.StatusOK {
		t.Fatalf("old kid: %d %v", status, body)
	}
	if status, body := api.appleLogin(map[string]any{"identityToken": validAppleToken(t, "apple-sub-6", "rot@example.com").sign(t)}); status != http.StatusOK {
		t.Fatalf("new kid: %d %v", status, body)
	}
	// A third sign-in with a known kid uses the cache.
	if status, body := api.appleLogin(map[string]any{"identityToken": validAppleToken(t, "apple-sub-6", "rot@example.com").sign(t)}); status != http.StatusOK {
		t.Fatalf("cached kid: %d %v", status, body)
	}
	mu.Lock()
	defer mu.Unlock()
	if fetches != 2 {
		t.Fatalf("key fetches = %d, want 2", fetches)
	}
}

func TestAppleLoginKeyServerDown(t *testing.T) {
	api := newTestAPI(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(handlers.SetAppleKeySource(srv.URL, srv.Client()))
	t.Setenv("APPLE_BUNDLE_IDS", testBundleID)

	tok := validAppleToken(t, "apple-sub-7", "down@example.com").sign(t)
	status, body := api.appleLogin(map[string]any{"identityToken": tok})
	if status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body = %v", status, body)
	}
}

func TestAppleLoginRequiresToken(t *testing.T) {
	api := newTestAPI(t)
	stubAppleKeyServer(t)

	for _, body := range []any{map[string]any{}, map[string]any{"identityToken": ""}} {
		status, out := api.appleLogin(body)
		if status != http.StatusBadRequest {
			t.Fatalf("body %v: status = %d, want 400; out = %v", body, status, out)
		}
	}
}

func TestAppleLoginNeedsEmailForNewAccount(t *testing.T) {
	api := newTestAPI(t)
	stubAppleKeyServer(t)

	tok := validAppleToken(t, "apple-sub-8", "")
	delete(tok.claims, "email")
	status, body := api.appleLogin(map[string]any{"identityToken": tok.sign(t)})
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %v", status, body)
	}
}

func TestAppleLoginRefusesEmailLinkedToAnotherAppleID(t *testing.T) {
	api := newTestAPI(t)
	stubAppleKeyServer(t)

	first := validAppleToken(t, "apple-sub-9", "pat@example.com").sign(t)
	if status, body := api.appleLogin(map[string]any{"identityToken": first}); status != http.StatusOK {
		t.Fatalf("first login: %d %v", status, body)
	}
	other := validAppleToken(t, "apple-sub-10", "pat@example.com").sign(t)
	status, body := api.appleLogin(map[string]any{"identityToken": other})
	if status != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body = %v", status, body)
	}
}

func TestAppleLoginLimitsRefetchesForUnknownKids(t *testing.T) {
	api := newTestAPI(t)
	key, _ := testAppleKeys(t)

	var mu sync.Mutex
	fetches := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		fetches++
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "RSA", "kid": "broken", "n": "!!", "e": "AQAB"}, // skipped, not fatal
			{
				"kty": "RSA", "kid": testKid, "alg": "RS256", "use": "sig",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
			},
		}})
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(handlers.SetAppleKeySource(srv.URL, srv.Client()))
	t.Setenv("APPLE_BUNDLE_IDS", testBundleID)

	if status, body := api.appleLogin(map[string]any{"identityToken": validAppleToken(t, "apple-sub-11", "q@example.com").sign(t)}); status != http.StatusOK {
		t.Fatalf("valid login: %d %v", status, body)
	}
	for i := 0; i < 5; i++ {
		tok := validAppleToken(t, "apple-sub-11", "q@example.com")
		tok.kid = fmt.Sprintf("made-up-%d", i)
		if status, _ := api.appleLogin(map[string]any{"identityToken": tok.sign(t)}); status != http.StatusUnauthorized {
			t.Fatalf("made-up kid %d: status = %d, want 401", i, status)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if fetches != 1 {
		t.Fatalf("key fetches = %d, want 1 (no refetch within the refresh interval)", fetches)
	}
}
