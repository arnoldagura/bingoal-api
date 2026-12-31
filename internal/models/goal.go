package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Goal struct {
	ID            uuid.UUID      `json:"id" gorm:"type:uuid;primaryKey"`
	BoardID       uuid.UUID      `json:"boardId" gorm:"type:uuid;index;not null"`
	Position      int            `json:"position" gorm:"not null"`
	Title         *string        `json:"title"`
	Description   *string        `json:"description"`
	Icon          *string        `json:"icon"`
	ImageURL      *string        `json:"imageUrl"`
	AssignedTo    *uuid.UUID     `json:"assignedTo" gorm:"type:uuid"`
	CompletedBy   *uuid.UUID     `json:"completedBy" gorm:"type:uuid"`
	Mood          *string        `json:"mood"`                                         // sage, terracotta, slate, sunrise
	Stamp         *string        `json:"stamp"`                                        // see checkStamp
	Status        string         `json:"status" gorm:"not null;default:'not_started'"` // not_started, in_progress, completed
	IsCompleted   bool           `json:"isCompleted" gorm:"default:false"`
	IsGraceSquare bool           `json:"isGraceSquare" gorm:"default:false"`
	Progress      int            `json:"progress" gorm:"default:0"`
	CompletedAt   *time.Time     `json:"completedAt"`
	RewardedAt    *time.Time     `json:"-"` // set once gems are paid, so repeat completions earn nothing
	CreatedAt     time.Time      `json:"createdAt"`
	UpdatedAt     time.Time      `json:"updatedAt"`
	DeletedAt     gorm.DeletedAt `json:"-" gorm:"index"`
	MiniGoals     []MiniGoal     `json:"miniGoals,omitempty" gorm:"foreignKey:GoalID"`
	Reflection    *Reflection    `json:"reflection,omitempty" gorm:"foreignKey:GoalID"`
	Memories      []GoalMemory   `json:"memories,omitempty" gorm:"foreignKey:GoalID"`

	// Transient fields — populated by API, not stored in DB
	CompletedByCount int  `json:"completedByCount,omitempty" gorm:"-"`
	CommentCount     int  `json:"commentCount,omitempty" gorm:"-"`
	VoteCount        int  `json:"voteCount,omitempty" gorm:"-"`
	UserVoted        bool `json:"userVoted,omitempty" gorm:"-"`
}

func (g *Goal) BeforeCreate(tx *gorm.DB) error {
	if g.ID == uuid.Nil {
		g.ID = uuid.New()
	}
	return nil
}

type UpdateGoalRequest struct {
	Title       *string    `json:"title"`
	Description *string    `json:"description"`
	Icon        *string    `json:"icon"`
	ImageURL    *string    `json:"imageUrl"`
	Mood        *string    `json:"mood"`
	Stamp       *string    `json:"stamp"`
	IsCompleted *bool      `json:"isCompleted"`
	AssignedTo  *uuid.UUID `json:"assignedTo"`
}

// ToggleGoalRequest sets completion explicitly, so a repeated request is harmless
type ToggleGoalRequest struct {
	Completed *bool `json:"completed"`
}
