package routes_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/handlers"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
)

// stubAppleTokenServer swaps any code for tokens of the given Apple ID and
// records which token was cancelled.
func stubAppleTokenServer(t *testing.T, sub string) (revoked *string) {
	t.Helper()
	stubAppleKeyServer(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPLE_BUNDLE_IDS", testBundleID)
	t.Setenv("APPLE_TEAM_ID", "TEAM")
	t.Setenv("APPLE_KEY_ID", "KEY")
	t.Setenv("APPLE_PRIVATE_KEY", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))

	revoked = new(string)
	idToken := validAppleToken(t, sub, "").sign(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := jwt.Parse(r.FormValue("client_secret"), func(*jwt.Token) (any, error) { return &key.PublicKey, nil },
			jwt.WithIssuer("TEAM"), jwt.WithSubject(testBundleID), jwt.WithAudience(appleIssuer))
		if err != nil || r.FormValue("client_id") != testBundleID {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/revoke" {
			*revoked = r.FormValue("token")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"refresh_token": "refresh-" + r.FormValue("code"), "id_token": idToken})
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(handlers.SetAppleAuthURL(srv.URL))
	return revoked
}

func TestDeletingAnAccountCancelsSignInWithApple(t *testing.T) {
	for name, tc := range map[string]struct{ codeOf, want string }{
		"own Apple ID":   {"apple-1", "refresh-fresh"},
		"someone else's": {"apple-2", ""},
	} {
		t.Run(name, func(t *testing.T) {
			api := newTestAPI(t)
			useFakeFiles(t)
			revoked := stubAppleTokenServer(t, tc.codeOf)
			leaver := api.user("leaver")
			database.DB.Model(&models.User{}).Where("id = ?", leaver.id).Update("apple_sub", "apple-1")

			if _, me := api.do(leaver, "GET", "/api/me", nil); me["appleLinked"] != true {
				t.Errorf("appleLinked = %v", me["appleLinked"])
			}
			status, _ := api.do(leaver, "DELETE", "/api/me", fiber.Map{"appleAuthorizationCode": "fresh"})
			if status != http.StatusNoContent {
				t.Errorf("delete = %d", status)
			}
			if *revoked != tc.want {
				t.Errorf("cancelled %q, want %q", *revoked, tc.want)
			}
		})
	}
}
