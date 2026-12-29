package models

import (
	"time"

	"github.com/google/uuid"
)

// Upload remembers who sent a photo, so it can be deleted with their account.
// A photo and its small copy are one upload.
type Upload struct {
	URL       string    `gorm:"primaryKey"`
	UserID    uuid.UUID `gorm:"type:uuid;index;not null"`
	Unwanted  bool      `gorm:"index;not null;default:false"` // the file still has to be deleted
	CreatedAt time.Time
}
