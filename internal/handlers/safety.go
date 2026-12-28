package handlers

import (
	"log"
	"os"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CreateReport saves a report about a comment, look back, photo or person on
// a shared board, and tells the admin (ADMIN_EMAIL). Reporting twice is harmless.
func CreateReport(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)
	var req models.CreateReportRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}
	report := models.Report{ReporterID: userID, Kind: req.Kind, ContentID: req.ContentID, BoardID: req.BoardID}
	if !isBoardMember(req.BoardID, userID) || !findReported(&report) {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Nothing to report there"})
	}
	result := database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&report)
	if result.Error != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to send report"})
	}
	if result.RowsAffected > 0 {
		tellAdmin(report)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// findReported fills in who and what is reported. False when it isn't on the board.
func findReported(report *models.Report) bool {
	onBoard := database.DB.Model(&models.Goal{}).Select("id").Where("board_id = ?", report.BoardID)
	found := database.DB.Where("id = ? AND goal_id IN (?)", report.ContentID, onBoard)
	switch report.Kind {
	case "comment":
		var comment models.Comment
		if found.First(&comment).Error != nil {
			return false
		}
		report.TargetUserID, report.Content = &comment.UserID, comment.Text
	case "perspective":
		var look models.SharedReflection
		if found.First(&look).Error != nil {
			return false
		}
		report.TargetUserID, report.Content = &look.UserID, look.Text
	case "photo":
		var photo models.GoalMemory
		if found.First(&photo).Error != nil {
			return false
		}
		report.Content = photo.ImageURL + " " + photo.Label
		var upload models.Upload
		if database.DB.Where("url = ?", photo.ImageURL).First(&upload).Error == nil {
			report.TargetUserID = &upload.UserID
		}
	case "member":
		var user models.User
		if !isBoardMember(report.BoardID, report.ContentID) || database.DB.First(&user, report.ContentID).Error != nil {
			return false
		}
		report.TargetUserID, report.Content = &user.ID, user.Name+" / "+user.DisplayName+" / "+user.Bio+" / "+user.AvatarURL
	default:
		return false
	}
	return true
}

func tellAdmin(report models.Report) {
	log.Printf("Report %s: %s %s on board %s", report.ID, report.Kind, report.ContentID, report.BoardID)
	email := os.Getenv("ADMIN_EMAIL")
	if email == "" {
		return
	}
	var admin models.User
	if err := database.DB.Where("email = ?", email).First(&admin).Error; err != nil {
		log.Printf("Report %s: no account for ADMIN_EMAIL: %v", report.ID, err)
		return
	}
	CreateNotification(admin.ID, "report_received", "New report: "+report.Kind, report.Content, nil)
}

// CreateBlock hides someone from the signed-in person, and removes them from
// that person's own boards.
func CreateBlock(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)
	var req models.CreateBlockRequest
	if err := c.BodyParser(&req); err != nil || req.UserID == uuid.Nil || req.UserID == userID {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid user ID"})
	}
	mine := database.DB.Model(&models.BoardMember{}).Select("board_id").Where("user_id = ?", userID)
	var shared int64
	database.DB.Model(&models.BoardMember{}).Where("user_id = ? AND board_id IN (?)", req.UserID, mine).Count(&shared)
	if shared == 0 {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "User not found"})
	}
	block := models.Block{BlockerID: userID, BlockedID: req.UserID}
	if err := database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&block).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to block"})
	}

	var owned []uuid.UUID
	database.DB.Model(&models.Board{}).Where("user_id = ?", userID).Pluck("id", &owned)
	for _, boardID := range owned {
		removeFromBoard(boardID, req.UserID, userID)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// GetBlocks lists the people the signed-in person has blocked.
func GetBlocks(c *fiber.Ctx) error {
	blocked := []models.MemberInfo{}
	err := database.DB.Model(&models.User{}).Select("id", "name", "display_name", "avatar_url").
		Where("id IN (?)", blockedBy(middleware.GetUserID(c))).Order("name").Find(&blocked).Error
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to load blocked people"})
	}
	return c.JSON(blocked)
}

// DeleteBlock lets someone be seen again.
func DeleteBlock(c *fiber.Ctx) error {
	blocked, err := uuid.Parse(c.Params("userId"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid user ID"})
	}
	if err := database.DB.Where("blocker_id = ? AND blocked_id = ?", middleware.GetUserID(c), blocked).
		Delete(&models.Block{}).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to unblock"})
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// blockedBy selects the ids of the people a user has blocked.
func blockedBy(userID uuid.UUID) *gorm.DB {
	return database.DB.Model(&models.Block{}).Select("blocked_id").Where("blocker_id = ?", userID)
}

func hasBlocked(blocker, blocked uuid.UUID) bool {
	var n int64
	database.DB.Model(&models.Block{}).Where("blocker_id = ? AND blocked_id = ?", blocker, blocked).Count(&n)
	return n > 0
}
