package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Vote represents an approval vote on a goal by a board member.
// A vote's presence means the user has approved the goal.
type Vote struct {
	ID        uuid.UUID  `json:"id" gorm:"type:uuid;primaryKey"`
	GoalID    uuid.UUID  `json:"goalId" gorm:"type:uuid;not null;uniqueIndex:idx_vote_goal_user"`
	UserID    uuid.UUID  `json:"userId" gorm:"type:uuid;not null;uniqueIndex:idx_vote_goal_user"`
	CreatedAt time.Time  `json:"createdAt"`
	User      PublicUser `json:"user" gorm:"foreignKey:UserID"`
}

func (v *Vote) BeforeCreate(tx *gorm.DB) error {
	if v.ID == uuid.Nil {
		v.ID = uuid.New()
	}
	return nil
}
