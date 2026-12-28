package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Report is something a member finds wrong on a shared board. It keeps a copy
// of what was reported, in case the original is changed or deleted.
type Report struct {
	ID           uuid.UUID  `gorm:"type:uuid;primaryKey"`
	ReporterID   uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:idx_report_once"`
	Kind         string     `gorm:"not null;uniqueIndex:idx_report_once"` // comment, perspective, photo, member
	ContentID    uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:idx_report_once"`
	BoardID      uuid.UUID  `gorm:"type:uuid;not null"`
	TargetUserID *uuid.UUID `gorm:"type:uuid;index"` // unknown for photos sent before uploads were recorded
	Content      string     `gorm:"type:text"`
	CreatedAt    time.Time
}

func (r *Report) BeforeCreate(tx *gorm.DB) error {
	if r.ID == uuid.Nil {
		r.ID = uuid.New()
	}
	return nil
}

type CreateReportRequest struct {
	Kind      string    `json:"kind"`
	BoardID   uuid.UUID `json:"boardId"`
	ContentID uuid.UUID `json:"contentId"` // the user's id when reporting a member
}

// Block hides one person from another.
type Block struct {
	BlockerID uuid.UUID `gorm:"type:uuid;primaryKey"`
	BlockedID uuid.UUID `gorm:"type:uuid;primaryKey;index"`
	CreatedAt time.Time
}

type CreateBlockRequest struct {
	UserID uuid.UUID `json:"userId"`
}
