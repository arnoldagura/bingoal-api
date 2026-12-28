package database

import (
	"strings"

	"github.com/arnold/bingoals-api/internal/models"
	"gorm.io/gorm"
)

// MovePhotos gives saved photos the store's new address. Without it they
// would keep loading from the old one, and outlive a deleted account.
// Safe to run at every start: photos already moved are left alone.
func MovePhotos(from, to string) error {
	from, to = strings.TrimRight(from, "/"), strings.TrimRight(to, "/")
	if from == "" || to == "" || from == to {
		return nil
	}
	from, to = from+"/", to+"/"
	return DB.Transaction(func(tx *gorm.DB) error {
		for _, photo := range []struct {
			model  any
			column string
		}{
			{&models.Upload{}, "url"},
			{&models.Goal{}, "image_url"},
			{&models.MiniGoal{}, "image_url"},
			{&models.GoalMemory{}, "image_url"},
			{&models.User{}, "avatar_url"},
		} {
			// Hidden (soft-deleted) rows too
			if err := tx.Unscoped().Model(photo.model).
				Where("substr("+photo.column+", 1, ?) = ?", len(from), from).
				UpdateColumn(photo.column, gorm.Expr("replace("+photo.column+", ?, ?)", from, to)).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
