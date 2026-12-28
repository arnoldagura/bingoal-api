package services

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResendMailSends(t *testing.T) {
	t.Setenv("RESEND_API_KEY", "test-key")
	t.Setenv("EMAIL_FROM", "Bingoals <no-reply@example.com>")
	var got map[string]any
	var key string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"id":"1"}`)
	}))
	defer server.Close()

	if err := (resendMail{url: server.URL}).Send(context.Background(), "anna@example.com", "Hi", "Text"); err != nil {
		t.Fatal(err)
	}
	if key != "Bearer test-key" || got["from"] != "Bingoals <no-reply@example.com>" || got["to"] != "anna@example.com" ||
		got["subject"] != "Hi" || got["text"] != "Text" {
		t.Errorf("sent %v with %q", got, key)
	}
}

func TestResendMailReportsFailuresWithoutTheAddress(t *testing.T) {
	t.Setenv("RESEND_API_KEY", "test-key")
	t.Setenv("EMAIL_FROM", "no-reply@example.com")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"name":"daily_quota_exceeded","message":"anna@example.com can't be reached"}`)
	}))
	defer server.Close()

	err := resendMail{url: server.URL}.Send(context.Background(), "anna@example.com", "Hi", "Text")
	if err == nil || !strings.Contains(err.Error(), "daily_quota_exceeded") || strings.Contains(err.Error(), "anna") {
		t.Errorf("err = %v", err)
	}
}

func TestResendMailNeedsItsSettings(t *testing.T) {
	t.Setenv("RESEND_API_KEY", "")
	t.Setenv("EMAIL_FROM", "")
	if err := (resendMail{url: "http://127.0.0.1:1"}).Send(context.Background(), "a@example.com", "Hi", "Text"); err == nil ||
		!strings.Contains(err.Error(), "RESEND_API_KEY") {
		t.Errorf("err = %v", err)
	}
}
