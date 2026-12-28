package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type SharedReflection struct {
	ID        uuid.UUID      `json:"id" gorm:"type:uuid;primaryKey"`
	GoalID    uuid.UUID      `json:"goalId" gorm:"type:uuid;index;not null"`
	UserID    uuid.UUID      `json:"userId" gorm:"type:uuid;not null"`
	Text      string         `json:"text" gorm:"type:text;not null"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
	DeletedAt gorm.DeletedAt `json:"-" gorm:"index"`

	User PublicUser `json:"user,omitempty" gorm:"foreignKey:UserID"`
}

func (r *SharedReflection) BeforeCreate(tx *gorm.DB) error {
	if r.ID == uuid.Nil {
		r.ID = uuid.New()
	}
	return nil
}

type UpsertPerspectiveRequest struct {
	Text string `json:"text"`
}
