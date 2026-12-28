package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type User struct {
	ID             uuid.UUID      `json:"id" gorm:"type:uuid;primaryKey"`
	Email          string         `json:"email" gorm:"uniqueIndex;not null"`
	Password       string         `json:"-"`
	AuthProvider   string         `json:"authProvider" gorm:"default:email"`
	AppleSub       *string        `json:"-" gorm:"uniqueIndex"` // Apple's stable user id, set once linked
	Name           string         `json:"name"`
	DisplayName    string         `json:"displayName"`
	AvatarURL      string         `json:"avatarUrl"`
	Bio            string         `json:"bio"`
	DailyStreak    int            `json:"dailyStreak" gorm:"default:0"`
	TotalGems      int            `json:"totalGems" gorm:"default:0"`
	LastActiveDate *time.Time     `json:"lastActiveDate"`
	SessionVersion int            `json:"-" gorm:"not null;default:0"` // raised to sign out every session
	FCMToken       string         `json:"-" gorm:"column:fcm_token"`
	CreatedAt      time.Time      `json:"createdAt"`
	UpdatedAt      time.Time      `json:"updatedAt"`
	DeletedAt      gorm.DeletedAt `json:"-" gorm:"index"`
	Boards         []Board        `json:"boards,omitempty" gorm:"foreignKey:UserID"`
}

// PublicUser is the part of a user that others on a shared board may see. Use
// it, never User, for anything sent to someone else: User holds the email.
type PublicUser struct {
	ID          uuid.UUID      `json:"id" gorm:"type:uuid;primaryKey"`
	Name        string         `json:"name"`
	DisplayName string         `json:"displayName"`
	AvatarURL   string         `json:"avatarUrl"`
	Bio         string         `json:"bio"`
	DeletedAt   gorm.DeletedAt `json:"-" gorm:"index"`
}

// TableName reads from the same table as User.
func (PublicUser) TableName() string { return "users" }

func (u *User) Level() string {
	switch {
	case u.TotalGems >= 2000:
		return "diamond"
	case u.TotalGems >= 500:
		return "gold"
	case u.TotalGems >= 100:
		return "silver"
	default:
		return "bronze"
	}
}

func (u *User) BeforeCreate(tx *gorm.DB) error {
	if u.ID == uuid.Nil {
		u.ID = uuid.New()
	}
	return nil
}

type RegisterRequest struct {
	Email    string `json:"email" validate:"required,email,max=254"`
	Password string `json:"password" validate:"required,min=8,max=128"`
	Name     string `json:"name" validate:"max=100"`
}

type LoginRequest struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required"`
}

type GoogleAuthRequest struct {
	IDToken string `json:"idToken" validate:"required"`
}

type AppleAuthRequest struct {
	IdentityToken string `json:"identityToken" validate:"required"`
	Name          string `json:"name" validate:"max=100"` // Apple sends the name only on first sign-in
}

type UpdateProfileRequest struct {
	DisplayName *string `json:"displayName" validate:"omitempty,max=100"`
	AvatarURL   *string `json:"avatarUrl" validate:"omitempty,max=500"`
	Bio         *string `json:"bio" validate:"omitempty,max=500"`
	Name        *string `json:"name" validate:"omitempty,max=100"`
}

type AuthResponse struct {
	Token string `json:"token"`
	User  User   `json:"user"`
}
