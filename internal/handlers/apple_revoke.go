package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// appleAuthURL is where Apple swaps and cancels tokens. Tests replace it.
var appleAuthURL = "https://appleid.apple.com/auth"

// SetAppleAuthURL points token calls at another server and returns a function
// that restores the previous one. Tests use it.
func SetAppleAuthURL(url string) (restore func()) {
	previous := appleAuthURL
	appleAuthURL = url
	return func() { appleAuthURL = previous }
}

// revokeApple cancels the person's Sign in with Apple link to the app. It
// needs a fresh authorization code from the app and the server's Apple key.
func revokeApple(code, sub string) error {
	secret, clientID, err := appleClientSecret()
	if err != nil {
		return err
	}
	form := url.Values{"client_id": {clientID}, "client_secret": {secret}, "code": {code}, "grant_type": {"authorization_code"}}
	body, err := postApple("/token", form)
	if err != nil {
		return err
	}
	var tokens struct {
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &tokens); err != nil {
		return fmt.Errorf("reading Apple's tokens: %w", err)
	}
	claims, err := verifyAppleIdentityToken(tokens.IDToken)
	if err != nil {
		return err
	}
	if claims.Subject != sub {
		return errors.New("the code belongs to another Apple ID")
	}
	_, err = postApple("/revoke", url.Values{"client_id": {clientID}, "client_secret": {secret},
		"token": {tokens.RefreshToken}, "token_type_hint": {"refresh_token"}})
	return err
}

func postApple(path string, form url.Values) ([]byte, error) {
	client := http.Client{Timeout: 10 * time.Second}
	res, err := client.PostForm(appleAuthURL+path, form)
	if err != nil {
		return nil, fmt.Errorf("apple %s: %w", path, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, appleKeysMaxBytes))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("apple %s: status %d", path, res.StatusCode)
	}
	return body, nil
}

// appleClientSecret signs a short-lived pass with the Sign in with Apple key.
func appleClientSecret() (secret, clientID string, err error) {
	teamID, keyID, pem := os.Getenv("APPLE_TEAM_ID"), os.Getenv("APPLE_KEY_ID"), os.Getenv("APPLE_PRIVATE_KEY")
	ids := appleBundleIDs()
	if teamID == "" || keyID == "" || pem == "" || len(ids) == 0 {
		return "", "", errors.New("APPLE_TEAM_ID, APPLE_KEY_ID or APPLE_PRIVATE_KEY is not set")
	}
	// Some dashboards store line breaks as the two characters \n.
	key, err := jwt.ParseECPrivateKeyFromPEM([]byte(strings.ReplaceAll(pem, `\n`, "\n")))
	if err != nil {
		return "", "", fmt.Errorf("APPLE_PRIVATE_KEY: %w", err)
	}
	now := time.Now()
	token := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.RegisteredClaims{
		Issuer: teamID, Subject: ids[0], Audience: jwt.ClaimStrings{appleIssuer},
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute)),
	})
	token.Header["kid"] = keyID
	secret, err = token.SignedString(key)
	return secret, ids[0], err
}
