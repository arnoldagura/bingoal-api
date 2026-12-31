package handlers

import (
	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"time"
)

func GetBoards(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)

	// Get personal boards (owned by user) + shared boards (user is a member)
	var boards []models.Board

	// Find board IDs where user is a member (for shared boards)
	var memberBoardIDs []uuid.UUID
	database.DB.Model(&models.BoardMember{}).
		Where("user_id = ?", userID).
		Pluck("board_id", &memberBoardIDs)

	query := database.DB.
		Preload("Goals").
		Preload("Members.User").
		Order("created_at DESC")

	if len(memberBoardIDs) > 0 {
		// Personal boards by user_id OR shared boards by membership
		query = query.Where("user_id = ? OR id IN ?", userID, memberBoardIDs)
	} else {
		query = query.Where("user_id = ?", userID)
	}

	if err := query.Find(&boards).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to fetch boards",
		})
	}

	completedByUser := completedSharedGoals(boards, userID)

	// Convert to summaries
	summaries := make([]models.BoardSummary, len(boards))
	for i, board := range boards {
		goalCount := 0
		completedCount := 0
		var completedPositions []int

		for _, goal := range board.Goals {
			if goal.Title == nil || *goal.Title == "" {
				continue // cleared goals keep their row
			}
			goalCount++
			done := goal.IsCompleted
			if board.BoardType == "shared" {
				done = completedByUser[goal.ID]
			}
			if done {
				completedCount++
				completedPositions = append(completedPositions, goal.Position)
			}
		}

		if completedPositions == nil {
			completedPositions = []int{}
		}

		// Build member info
		var members []models.MemberInfo
		for _, m := range board.Members {
			members = append(members, models.MemberInfo{
				ID:          m.UserID,
				Name:        m.User.Name,
				DisplayName: m.User.DisplayName,
				AvatarURL:   m.User.AvatarURL,
				Role:        m.Role,
			})
		}

		summaries[i] = models.BoardSummary{
			ID:                 board.ID,
			Title:              board.Title,
			Year:               board.Year,
			GridSize:           board.GridSize,
			Category:           board.Category,
			BoardType:          board.BoardType,
			MaxMembers:         board.MaxMembers,
			IsDefault:          board.IsDefault,
			GoalCount:          goalCount,
			CompletedCount:     completedCount,
			CompletedPositions: completedPositions,
			MemberCount:        len(board.Members),
			Members:            members,
		}
	}

	return c.JSON(summaries)
}

// completedSharedGoals returns the goals this user has completed across all the
// given shared boards, using a single query.
func completedSharedGoals(boards []models.Board, userID uuid.UUID) map[uuid.UUID]bool {
	var goalIDs []uuid.UUID
	for _, board := range boards {
		if board.BoardType != "shared" {
			continue
		}
		for _, goal := range board.Goals {
			goalIDs = append(goalIDs, goal.ID)
		}
	}
	completed := make(map[uuid.UUID]bool)
	if len(goalIDs) == 0 {
		return completed
	}
	var completedIDs []uuid.UUID
	database.DB.Model(&models.GoalMember{}).
		Where("goal_id IN ? AND user_id = ? AND is_completed = true", goalIDs, userID).
		Pluck("goal_id", &completedIDs)
	for _, id := range completedIDs {
		completed[id] = true
	}
	return completed
}

// boardIDsByType separates personal boards from shared ones, where every
// member has their own progress.
func boardIDsByType(boards []models.Board) (personal, shared []uuid.UUID) {
	for _, board := range boards {
		if board.BoardType == "shared" {
			shared = append(shared, board.ID)
		} else {
			personal = append(personal, board.ID)
		}
	}
	return personal, shared
}

func GetBoard(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)
	boardID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid board ID",
		})
	}

	var board models.Board
	if err := database.DB.
		Where("id = ?", boardID).
		Preload("Goals", func(db *gorm.DB) *gorm.DB {
			return db.Order("position ASC")
		}).
		Preload("Goals.MiniGoals").
		Preload("Goals.Reflection").
		Preload("Goals.Memories", func(db *gorm.DB) *gorm.DB {
			return db.Order("created_at ASC")
		}).
		Preload("Members.User").
		First(&board).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Board not found",
		})
	}

	// Check access: user must be owner or a member
	if board.UserID != userID {
		var membership models.BoardMember
		if err := database.DB.Where("board_id = ? AND user_id = ?", boardID, userID).First(&membership).Error; err != nil {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
				"error": "Board not found",
			})
		}
	}

	// Overlay per-member status for shared boards
	overlayMemberStatus(board.Goals, board.BoardType, userID)

	// Batch-fetch comment counts for all goals (single query)
	var goalIDs []uuid.UUID
	for _, g := range board.Goals {
		goalIDs = append(goalIDs, g.ID)
	}
	if len(goalIDs) > 0 {
		type countRow struct {
			GoalID uuid.UUID
			Count  int
		}

		// Batch comment counts
		var commentRows []countRow
		database.DB.Model(&models.Comment{}).
			Select("goal_id, COUNT(*) as count").
			Where("goal_id IN ?", goalIDs).
			Group("goal_id").
			Scan(&commentRows)
		commentMap := make(map[uuid.UUID]int)
		for _, r := range commentRows {
			commentMap[r.GoalID] = r.Count
		}

		// Batch vote counts
		var voteRows []countRow
		database.DB.Model(&models.Vote{}).
			Select("goal_id, COUNT(*) as count").
			Where("goal_id IN ?", goalIDs).
			Group("goal_id").
			Scan(&voteRows)
		voteMap := make(map[uuid.UUID]int)
		for _, r := range voteRows {
			voteMap[r.GoalID] = r.Count
		}

		// User's own votes
		var userVotedIDs []uuid.UUID
		database.DB.Model(&models.Vote{}).
			Select("goal_id").
			Where("goal_id IN ? AND user_id = ?", goalIDs, userID).
			Pluck("goal_id", &userVotedIDs)
		userVotedSet := make(map[uuid.UUID]bool)
		for _, id := range userVotedIDs {
			userVotedSet[id] = true
		}

		for i := range board.Goals {
			gid := board.Goals[i].ID
			board.Goals[i].CommentCount = commentMap[gid]
			board.Goals[i].VoteCount = voteMap[gid]
			board.Goals[i].UserVoted = userVotedSet[gid]
		}
	}

	return c.JSON(board)
}

func CreateBoard(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)

	var req models.CreateBoardRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	if req.Title == "" || len(req.Title) > 200 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Title is required and must be under 200 characters",
		})
	}
	if err := checkWords(&req.Title); err != nil {
		return err
	}

	year := req.Year
	if year == 0 {
		year = time.Now().Year()
	}

	gridSize := req.GridSize
	if gridSize != 3 && gridSize != 4 && gridSize != 5 && gridSize != 7 {
		gridSize = 5
	}

	var count int64
	database.DB.Model(&models.Board{}).Where("user_id = ?", userID).Count(&count)

	boardType := req.BoardType
	if boardType != "shared" {
		boardType = "personal"
	}

	maxMembers := req.MaxMembers
	if maxMembers <= 0 {
		maxMembers = 5
	}

	board := models.Board{
		UserID:           userID,
		Title:            req.Title,
		Year:             year,
		GridSize:         gridSize,
		Category:         req.Category,
		BoardType:        boardType,
		MaxMembers:       maxMembers,
		GraceSquareTitle: req.GraceSquareTitle,
		IsDefault:        count == 0,
	}

	if err := database.DB.Create(&board).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to create board",
		})
	}

	member := models.BoardMember{
		BoardID: board.ID,
		UserID:  userID,
		Role:    "owner",
	}
	database.DB.Create(&member)

	database.DB.Preload("Goals", func(db *gorm.DB) *gorm.DB {
		return db.Order("position ASC")
	}).Preload("Members.User").First(&board, board.ID)

	return c.Status(fiber.StatusCreated).JSON(board)
}

func UpdateBoard(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)
	boardID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid board ID",
		})
	}

	var board models.Board
	if err := database.DB.Where("id = ? AND user_id = ?", boardID, userID).First(&board).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Board not found",
		})
	}

	var req models.UpdateBoardRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}
	if err := checkWords(req.Title); err != nil {
		return err
	}
	if err := checkStamp(req.Stamp, board.BoardType); err != nil {
		return err
	}

	if req.Title != nil {
		board.Title = *req.Title
	}
	if req.Stamp != nil {
		board.Stamp = req.Stamp
	}

	if req.IsDefault != nil && *req.IsDefault {
		database.DB.Model(&models.Board{}).
			Where("user_id = ? AND id != ?", userID, boardID).
			Update("is_default", false)
		board.IsDefault = true
	}

	if req.RequireVotes != nil {
		board.RequireVotes = *req.RequireVotes
	}
	if req.VoteThreshold != nil && *req.VoteThreshold > 0 {
		board.VoteThreshold = *req.VoteThreshold
	}

	if err := database.DB.Save(&board).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to update board",
		})
	}

	return c.JSON(board)
}

func DeleteBoard(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)
	boardID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid board ID",
		})
	}

	var count int64
	database.DB.Model(&models.Board{}).Where("user_id = ?", userID).Count(&count)

	var board models.Board
	if err := database.DB.Where("id = ? AND user_id = ?", boardID, userID).First(&board).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Board not found",
		})
	}

	wasDefault := board.IsDefault

	goals := database.DB.Model(&models.Goal{}).Select("id").Where("board_id = ?", boardID)
	photos, err := photosOnGoals(database.DB, goals)
	if err != nil {
		return err
	}
	err = database.DB.Transaction(func(tx *gorm.DB) error {
		// What has photos goes too, or they would still count as used
		for _, content := range []any{&models.GoalMemory{}, &models.MiniGoal{}} {
			if err := tx.Where("goal_id IN (?)", goals).Delete(content).Error; err != nil {
				return err
			}
		}
		if err := tx.Where("board_id = ?", boardID).Delete(&models.Goal{}).Error; err != nil {
			return err
		}
		return tx.Delete(&board).Error
	})
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to delete board",
		})
	}
	deletePhotos(photos...)

	if wasDefault {
		var newDefault models.Board
		if err := database.DB.Where("user_id = ?", userID).First(&newDefault).Error; err == nil {
			newDefault.IsDefault = true
			database.DB.Save(&newDefault)
		}
	}

	return c.SendStatus(fiber.StatusNoContent)
}
