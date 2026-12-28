package routes_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/arnold/bingoals-api/internal/routes"
)

func TestTheSignInLimitCountsEachVisitorApart(t *testing.T) {
	app := routes.NewApp()
	routes.Setup(app)
	try := func(headers map[string]string) int {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		res, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		return res.StatusCode
	}
	first := map[string]string{"CF-Connecting-IP": "203.0.113.7"}
	for range 10 {
		if status := try(first); status != http.StatusBadRequest {
			t.Fatalf("within the limit: %d", status)
		}
	}
	if status := try(first); status != http.StatusTooManyRequests {
		t.Errorf("eleventh call: %d, want 429", status)
	}
	if status := try(map[string]string{"CF-Connecting-IP": "203.0.113.8"}); status != http.StatusBadRequest {
		t.Errorf("someone else: %d, want 400", status)
	}
	// Anyone can send this header, so it must not give new tries.
	if status := try(map[string]string{"CF-Connecting-IP": "203.0.113.7", "X-Forwarded-For": "203.0.113.9"}); status != http.StatusTooManyRequests {
		t.Errorf("made-up forwarded address: %d, want 429", status)
	}
	// Without Render in front, as on a developer's computer.
	for range 10 {
		try(nil)
	}
	if status := try(nil); status != http.StatusTooManyRequests {
		t.Errorf("eleventh direct call: %d, want 429", status)
	}
}
