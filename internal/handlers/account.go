package handlers

import (
	"log"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/arnold/bingoals-api/internal/services"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DeleteAccount removes the signed-in person and everything of theirs for
// good: their boards (also for other members), what they added to other
// people's boards, and their photos.
func DeleteAccount(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)
	var user models.User
	if err := database.DB.First(&user, userID).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "User not found"})
	}
	var req struct {
		AppleAuthorizationCode string `json:"appleAuthorizationCode"`
	}
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&req); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
		}
	}

	var owned, joined []uuid.UUID
	database.DB.Model(&models.Board{}).Where("user_id = ?", userID).Pluck("id", &owned)
	database.DB.Model(&models.BoardMember{}).Where("user_id = ? AND board_id NOT IN (?)", userID,
		database.DB.Model(&models.Board{}).Select("id").Where("user_id = ?", userID)).Pluck("board_id", &joined)

	if err := database.DB.Transaction(func(tx *gorm.DB) error { return deleteAccount(tx, user) }); err != nil {
		log.Printf("Deleting account %s failed: %v", userID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to delete account"})
	}

	if user.AppleSub != nil && req.AppleAuthorizationCode != "" {
		if err := revokeApple(req.AppleAuthorizationCode, *user.AppleSub); err != nil {
			log.Printf("Cancelling Sign in with Apple failed: %v", err)
		}
	}
	for _, boardID := range owned {
		WS.DisconnectAll(boardID)
	}
	for _, boardID := range joined {
		WS.Disconnect(boardID, userID)
		WS.Broadcast(boardID, userID, WSEvent{Type: EventMemberLeft, BoardID: boardID.String(), UserID: userID.String()})
	}
	go services.DeleteUnwantedFiles()
	return c.SendStatus(fiber.StatusNoContent)
}

// deleteAccount works on hidden (soft-deleted) rows too, and goes from the
// outside in, because the database refuses to delete a row others point to.
func deleteAccount(tx *gorm.DB, user models.User) error {
	tx = tx.Unscoped().Session(&gorm.Session{})
	boards := tx.Model(&models.Board{}).Select("id").Where("user_id = ?", user.ID)
	goals := tx.Model(&models.Goal{}).Select("id").Where("board_id IN (?)", boards)
	steps := tx.Model(&models.MiniGoal{}).Select("id").Where("goal_id IN (?)", goals)
	uploads := tx.Model(&models.Upload{}).Select("url").Where("user_id = ?", user.ID)

	photos, err := photosOnBoards(tx, boards, goals)
	if err != nil {
		return err
	}
	photos = append(photos, user.AvatarURL)

	type deletion struct {
		model any
		where string
		args  []any
	}
	for _, d := range []deletion{
		{&models.MiniGoalMember{}, "user_id = ? OR mini_goal_id IN (?)", []any{user.ID, steps}},
		{&models.GoalMember{}, "user_id = ? OR goal_id IN (?)", []any{user.ID, goals}},
		{&models.Comment{}, "user_id = ? OR goal_id IN (?)", []any{user.ID, goals}},
		{&models.Reaction{}, "user_id = ? OR goal_id IN (?)", []any{user.ID, goals}},
		{&models.SharedReflection{}, "user_id = ? OR goal_id IN (?)", []any{user.ID, goals}},
		{&models.Vote{}, "user_id = ? OR goal_id IN (?)", []any{user.ID, goals}},
		{&models.GoalMemory{}, "goal_id IN (?) OR image_url IN (?)", []any{goals, uploads}},
		{&models.Reflection{}, "goal_id IN (?)", []any{goals}},
		{&models.MiniGoal{}, "goal_id IN (?)", []any{goals}},
		{&models.Goal{}, "board_id IN (?)", []any{boards}},
		{&models.Activity{}, "user_id = ? OR board_id IN (?)", []any{user.ID, boards}},
		{&models.BoardInvite{}, "inviter_id = ? OR board_id IN (?)", []any{user.ID, boards}},
		{&models.BoardMember{}, "user_id = ? OR board_id IN (?)", []any{user.ID, boards}},
		{&models.Report{}, "reporter_id = ? OR target_user_id = ?", []any{user.ID, user.ID}},
		{&models.Block{}, "blocker_id = ? OR blocked_id = ?", []any{user.ID, user.ID}},
		{&models.Notification{}, "user_id = ?", []any{user.ID}},
		{&models.PasswordReset{}, "user_id = ?", []any{user.ID}},
		{&models.Board{}, "user_id = ?", []any{user.ID}},
	} {
		if err := tx.Where(d.where, d.args...).Delete(d.model).Error; err != nil {
			return err
		}
	}
	if err := cleanOtherBoards(tx, user.ID, uploads); err != nil {
		return err
	}
	if err := tx.Delete(&user).Error; err != nil {
		return err
	}
	return markUnwanted(tx, user.ID, photos)
}

// photosOnBoards lists every photo shown on the boards.
func photosOnBoards(tx *gorm.DB, boards, goals *gorm.DB) ([]string, error) {
	var all []string
	for _, source := range []*gorm.DB{
		tx.Model(&models.Goal{}).Where("board_id IN (?)", boards),
		tx.Model(&models.GoalMemory{}).Where("goal_id IN (?)", goals),
		tx.Model(&models.MiniGoal{}).Where("goal_id IN (?)", goals),
	} {
		var urls []string
		if err := source.Where("image_url IS NOT NULL").Pluck("image_url", &urls).Error; err != nil {
			return nil, err
		}
		all = append(all, urls...)
	}
	return all, nil
}

// cleanOtherBoards takes the person and their photos off goals that stay.
func cleanOtherBoards(tx *gorm.DB, userID uuid.UUID, uploads *gorm.DB) error {
	for _, column := range []string{"completed_by", "assigned_to"} {
		if err := tx.Model(&models.Goal{}).Where(column+" = ?", userID).UpdateColumn(column, nil).Error; err != nil {
			return err
		}
	}
	for _, model := range []any{&models.Goal{}, &models.MiniGoal{}} {
		if err := tx.Model(model).Where("image_url IN (?)", uploads).UpdateColumn("image_url", nil).Error; err != nil {
			return err
		}
	}
	// A goal that lost its board photo shows its oldest remaining one.
	return tx.Exec(`UPDATE goal_memories SET is_board_image = ? WHERE deleted_at IS NULL
		AND goal_id NOT IN (SELECT goal_id FROM goal_memories WHERE is_board_image = ? AND deleted_at IS NULL)
		AND id = (SELECT m.id FROM goal_memories m WHERE m.goal_id = goal_memories.goal_id AND m.deleted_at IS NULL
			ORDER BY m.created_at, m.id LIMIT 1)`, true, true).Error
}

// markUnwanted puts files on the list to delete: all the person sent, and
// older ones on their boards that nobody else sent or still uses.
func markUnwanted(tx *gorm.DB, userID uuid.UUID, photos []string) error {
	if err := tx.Model(&models.Upload{}).Where("user_id = ?", userID).UpdateColumn("unwanted", true).Error; err != nil {
		return err
	}
	for _, url := range photos {
		if !services.Files.Owns(url) {
			continue
		}
		used, err := photoInUse(tx, url)
		if err != nil {
			return err
		}
		if used {
			continue
		}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "url"}}, DoUpdates: clause.AssignmentColumns([]string{"unwanted"})}).
			Create(&models.Upload{URL: url, UserID: userID, Unwanted: true}).Error; err != nil {
			return err
		}
	}
	return nil
}

func photoInUse(tx *gorm.DB, url string) (bool, error) {
	for model, column := range map[any]string{
		&models.GoalMemory{}: "image_url", &models.Goal{}: "image_url", &models.MiniGoal{}: "image_url", &models.User{}: "avatar_url",
	} {
		var n int64
		if err := tx.Model(model).Where(column+" = ?", url).Count(&n).Error; err != nil || n > 0 {
			return n > 0, err
		}
	}
	return false, nil
}
