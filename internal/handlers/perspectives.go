package handlers

import (
	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

// UpsertPerspective creates or updates the current user's perspective on a completed goal
func UpsertPerspective(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)
	goalID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid goal ID",
		})
	}

	var req models.UpsertPerspectiveRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	if req.Text == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Perspective text is required",
		})
	}
	if err := checkWords(&req.Text); err != nil {
		return err
	}

	// Check goal exists and user has board access
	var goal models.Goal
	if err := database.DB.First(&goal, goalID).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Goal not found",
		})
	}

	if !isBoardMember(goal.BoardID, userID) {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "You don't have access to this board",
		})
	}

	// Upsert: find existing or create new
	var reflection models.SharedReflection
	result := database.DB.Where("goal_id = ? AND user_id = ?", goalID, userID).First(&reflection)

	if result.Error != nil {
		// Create new
		reflection = models.SharedReflection{
			GoalID: goalID,
			UserID: userID,
			Text:   req.Text,
		}
		if err := database.DB.Create(&reflection).Error; err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to save perspective",
			})
		}
	} else {
		// Update existing
		if err := database.DB.Model(&reflection).Update("text", req.Text).Error; err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to update perspective",
			})
		}
	}

	// Preload user for response
	database.DB.Preload("User").First(&reflection, reflection.ID)

	// Notify goal owner if different from commenter
	if goal.CompletedBy != nil && *goal.CompletedBy != userID {
		var author models.User
		database.DB.First(&author, userID)
		name := author.DisplayName
		if name == "" {
			name = author.Name
		}
		goalTitle := ""
		if goal.Title != nil {
			goalTitle = *goal.Title
		}
		notifyFrom(userID, *goal.CompletedBy, "perspective_added",
			"New perspective!",
			name+" shared a perspective on \""+goalTitle+"\"",
			map[string]interface{}{"boardId": goal.BoardID.String(), "goalId": goalID.String()},
		)
	}

	// Broadcast via WebSocket
	WS.Broadcast(goal.BoardID, userID, WSEvent{
		Type:    EventPerspectiveAdded,
		BoardID: goal.BoardID.String(),
		UserID:  userID.String(),
		Data: map[string]interface{}{
			"goalId": goalID.String(),
		},
	})

	return c.Status(fiber.StatusOK).JSON(reflection)
}

// GetPerspectives returns all member perspectives for a goal
func GetPerspectives(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)
	goalID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid goal ID",
		})
	}

	var goal models.Goal
	if err := database.DB.First(&goal, goalID).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Goal not found",
		})
	}

	if !isBoardMember(goal.BoardID, userID) {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "You don't have access to this board",
		})
	}

	var reflections []models.SharedReflection
	database.DB.Where("goal_id = ? AND user_id NOT IN (?)", goalID, blockedBy(userID)).
		Preload("User").
		Order("created_at ASC").
		Find(&reflections)

	return c.JSON(reflections)
}
