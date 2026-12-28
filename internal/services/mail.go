package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

// Mailer sends plain-text emails.
type Mailer interface {
	Send(ctx context.Context, to, subject, text string) error
}

// Mail is how emails go out. Tests replace it.
var Mail Mailer = resendMail{url: "https://api.resend.com/emails"}

// resendMail sends through Resend's web API, because Render's free plan blocks
// the usual email ports.
type resendMail struct{ url string }

func (m resendMail) Send(ctx context.Context, to, subject, text string) error {
	key, from := os.Getenv("RESEND_API_KEY"), os.Getenv("EMAIL_FROM")
	if key == "" || from == "" {
		return errors.New("RESEND_API_KEY or EMAIL_FROM is not set")
	}
	body, err := json.Marshal(map[string]string{"from": from, "to": to, "subject": subject, "text": text})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")

	client := http.Client{Timeout: 10 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 300 {
		return nil
	}
	// Only the error's name: its message can contain the person's address.
	var failure struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&failure)
	return fmt.Errorf("resend answered %d %s", res.StatusCode, failure.Name)
}
