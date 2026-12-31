package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Board struct {
	ID               uuid.UUID      `json:"id" gorm:"type:uuid;primaryKey"`
	UserID           uuid.UUID      `json:"userId" gorm:"type:uuid;index;not null"`
	Title            string         `json:"title" gorm:"not null"`
	Year             int            `json:"year" gorm:"not null"`
	GridSize         int            `json:"gridSize" gorm:"not null;default:5"`
	Category         *string        `json:"category" gorm:"default:null"`
	BoardType        string         `json:"boardType" gorm:"not null;default:'personal'"` // personal, shared
	MaxMembers       int            `json:"maxMembers" gorm:"not null;default:5"`
	GraceSquareTitle *string        `json:"graceSquareTitle" gorm:"default:null"`
	IsDefault        bool           `json:"isDefault" gorm:"default:false"`
	RequireVotes     bool           `json:"requireVotes" gorm:"default:false"`
	VoteThreshold    int            `json:"voteThreshold" gorm:"default:3"`
	Stamp            *string        `json:"stamp"` // for goals without one of their own, see checkStamp
	CreatedAt        time.Time      `json:"createdAt"`
	UpdatedAt        time.Time      `json:"updatedAt"`
	DeletedAt        gorm.DeletedAt `json:"-" gorm:"index"`
	Goals            []Goal         `json:"goals,omitempty" gorm:"foreignKey:BoardID"`
	Members          []BoardMember  `json:"members,omitempty" gorm:"foreignKey:BoardID"`
}

func (b *Board) BeforeCreate(tx *gorm.DB) error {
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	return nil
}

// Board DTOs
type CreateBoardRequest struct {
	Title            string  `json:"title" validate:"required,max=200"`
	Year             int     `json:"year"`
	GridSize         int     `json:"gridSize"`
	Category         *string `json:"category" validate:"omitempty,max=50"`
	BoardType        string  `json:"boardType" validate:"omitempty,max=20"` // personal (default), shared
	MaxMembers       int     `json:"maxMembers"`
	GraceSquareTitle *string `json:"graceSquareTitle" validate:"omitempty,max=200"`
}

type UpdateBoardRequest struct {
	Title         *string `json:"title" validate:"omitempty,max=200"`
	IsDefault     *bool   `json:"isDefault"`
	RequireVotes  *bool   `json:"requireVotes"`
	VoteThreshold *int    `json:"voteThreshold"`
	Stamp         *string `json:"stamp"`
}

type BoardSummary struct {
	ID                 uuid.UUID    `json:"id"`
	Title              string       `json:"title"`
	Year               int          `json:"year"`
	GridSize           int          `json:"gridSize"`
	Category           *string      `json:"category"`
	BoardType          string       `json:"boardType"`
	MaxMembers         int          `json:"maxMembers"`
	IsDefault          bool         `json:"isDefault"`
	GoalCount          int          `json:"goalCount"`
	CompletedCount     int          `json:"completedCount"`
	CompletedPositions []int        `json:"completedPositions"`
	MemberCount        int          `json:"memberCount"`
	Members            []MemberInfo `json:"members,omitempty"`
}

// MemberInfo is a lightweight user summary for board member lists
type MemberInfo struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	DisplayName string    `json:"displayName"`
	AvatarURL   string    `json:"avatarUrl"`
	Role        string    `json:"role"`
}
