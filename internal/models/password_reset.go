package models

import (
	"time"

	"github.com/google/uuid"
)

// PasswordReset is the latest reset code of an account, one row per person.
// The row stays after the code is used, because it also counts the emails.
type PasswordReset struct {
	UserID    uuid.UUID `gorm:"type:uuid;primaryKey"`
	CodeHash  string    // empty when there is no code to use
	ExpiresAt time.Time
	Tries     int `gorm:"not null;default:0"`
	SentAt    time.Time
	DayStart  time.Time // when counting SentToday began
	SentToday int       `gorm:"not null;default:0"`
}

type ForgotPasswordRequest struct {
	Email string `json:"email"`
}

type ResetPasswordRequest struct {
	Email    string `json:"email"`
	Code     string `json:"code"`
	Password string `json:"password"`
}
