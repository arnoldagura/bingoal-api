package handlers

import (
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// deleteGoalContent removes everything attached to a goal. A cleared square
// keeps its goal row, so anything left would show up on the next goal there.
func deleteGoalContent(tx *gorm.DB, goalID uuid.UUID) error {
	steps := tx.Model(&models.MiniGoal{}).Select("id").Where("goal_id = ?", goalID)
	if err := tx.Where("mini_goal_id IN (?)", steps).Delete(&models.MiniGoalMember{}).Error; err != nil {
		return err
	}
	for _, content := range []any{
		&models.MiniGoal{},
		&models.GoalMemory{},
		&models.Comment{},
		&models.Reaction{},
		&models.SharedReflection{},
		&models.Vote{},
	} {
		if err := tx.Where("goal_id = ?", goalID).Delete(content).Error; err != nil {
			return err
		}
	}
	// Remove for good: a goal can have only one entry, so a hidden one would block the next
	if err := tx.Unscoped().Where("goal_id = ?", goalID).Delete(&models.Reflection{}).Error; err != nil {
		return err
	}
	// Reset rather than delete: the row remembers that gems were already paid
	return tx.Model(&models.GoalMember{}).Where("goal_id = ?", goalID).Updates(map[string]any{
		"status": "not_started", "is_completed": false, "progress": 0, "completed_at": nil,
	}).Error
}
