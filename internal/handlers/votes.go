package handlers

import (
	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

// ToggleVote adds or removes an approval vote on a goal.
// Toggling: if the user already voted → remove, else → add.
func ToggleVote(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)
	goalID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid goal ID",
		})
	}

	// Check goal exists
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

	// Toggle: if vote exists delete it, otherwise create it
	var existing models.Vote
	err = database.DB.Where("goal_id = ? AND user_id = ?", goalID, userID).First(&existing).Error
	if err == nil {
		// Vote exists → remove
		database.DB.Delete(&existing)

		WS.Broadcast(goal.BoardID, userID, WSEvent{
			Type:    EventVoteUpdated,
			BoardID: goal.BoardID.String(),
			UserID:  userID.String(),
			Data:    map[string]interface{}{"goalId": goalID.String(), "voted": false},
		})

		return c.JSON(fiber.Map{"voted": false})
	}

	// Vote does not exist → add
	vote := models.Vote{
		GoalID: goalID,
		UserID: userID,
	}
	if err := database.DB.Create(&vote).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to add vote",
		})
	}
	database.DB.Preload("User").First(&vote, vote.ID)

	// Log activity
	LogActivity(goal.BoardID, userID, "vote_added", &goalID, nil)

	// Notify goal owner if different from voter
	if goal.CompletedBy != nil && *goal.CompletedBy != userID {
		var voter models.User
		database.DB.First(&voter, userID)
		name := voter.DisplayName
		if name == "" {
			name = voter.Name
		}
		goalTitle := ""
		if goal.Title != nil {
			goalTitle = *goal.Title
		}
		CreateNotification(*goal.CompletedBy, "vote_received",
			"New approval!",
			name+" approved \""+goalTitle+"\"",
			map[string]interface{}{"boardId": goal.BoardID.String(), "goalId": goalID.String()},
		)
	}

	WS.Broadcast(goal.BoardID, userID, WSEvent{
		Type:    EventVoteUpdated,
		BoardID: goal.BoardID.String(),
		UserID:  userID.String(),
		Data:    map[string]interface{}{"goalId": goalID.String(), "voted": true},
	})

	return c.Status(fiber.StatusCreated).JSON(fiber.Map{"voted": true, "vote": vote})
}

// GetGoalVotes returns all approval votes for a goal.
func GetGoalVotes(c *fiber.Ctx) error {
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

	var votes []models.Vote
	database.DB.Where("goal_id = ?", goalID).
		Preload("User").
		Order("created_at ASC").
		Find(&votes)

	return c.JSON(votes)
}
