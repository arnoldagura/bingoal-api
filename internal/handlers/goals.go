package handlers

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func UpdateGoal(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)
	boardID, err := uuid.Parse(c.Params("boardId"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid board ID",
		})
	}

	position, err := strconv.Atoi(c.Params("position"))
	if err != nil || position < 0 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid position",
		})
	}
	var board models.Board
	if err := database.DB.First(&board, boardID).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Board not found",
		})
	}

	// Check access: owner or member
	if board.UserID != userID && !isBoardMember(boardID, userID) {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Board not found",
		})
	}

	maxPosition := board.GridSize*board.GridSize - 1
	if position > maxPosition {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid position for this board's grid size",
		})
	}

	var goal models.Goal
	isNew := false
	if err := database.DB.Where("board_id = ? AND position = ?", boardID, position).First(&goal).Error; err != nil {

		goal = models.Goal{
			BoardID:  boardID,
			Position: position,
		}
		isNew = true
	}

	var req models.UpdateGoalRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}
	if err := checkWords(req.Title, req.Description); err != nil {
		return err
	}
	if err := checkPhoto(req.ImageURL, goal.ImageURL); err != nil {
		return err
	}
	if err := checkIcon(req.Icon, goal.Icon); err != nil {
		return err
	}
	if err := checkStamp(req.Stamp, board.BoardType); err != nil {
		return err
	}

	if req.Title != nil {
		goal.Title = req.Title
	}
	if req.Description != nil {
		goal.Description = req.Description
	}
	if req.Icon != nil {
		goal.Icon = req.Icon
	}
	if req.ImageURL != nil {
		goal.ImageURL = req.ImageURL
	}
	if req.Mood != nil {
		goal.Mood = req.Mood
	}
	if req.Stamp != nil {
		goal.Stamp = req.Stamp
	}
	if req.IsCompleted != nil {
		goal.IsCompleted = *req.IsCompleted
		if *req.IsCompleted {
			goal.Status = "completed"
			now := time.Now()
			goal.CompletedAt = &now
		} else {
			goal.Status = "not_started"
			goal.CompletedAt = nil
		}
	}

	// Clear goal: when title is set to empty string, reset everything
	clearing := req.Title != nil && *req.Title == ""
	if clearing {
		goal.Description = nil
		goal.Icon = nil
		goal.ImageURL = nil
		goal.Mood = nil
		goal.Stamp = nil
		goal.Status = "not_started"
		goal.IsCompleted = false
		goal.Progress = 0
		goal.CompletedAt = nil
		goal.CompletedBy = nil
	}

	var photos []string
	if !isNew && (clearing || req.ImageURL != nil) {
		if photos, err = photosOnGoals(database.DB, []uuid.UUID{goal.ID}); err != nil {
			return err
		}
	}

	if isNew {
		if err := database.DB.Create(&goal).Error; err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to create goal",
			})
		}
	} else {
		err := database.DB.Transaction(func(tx *gorm.DB) error {
			if clearing {
				if err := deleteGoalContent(tx, goal.ID); err != nil {
					return err
				}
			}
			return tx.Save(&goal).Error
		})
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to update goal",
			})
		}
		deletePhotos(photos...)
	}

	// Broadcast goal update to other connected clients
	if board.BoardType == "shared" {
		WS.Broadcast(boardID, userID, WSEvent{
			Type:    EventGoalUpdated,
			BoardID: boardID.String(),
			UserID:  userID.String(),
			Data:    goal,
		})
	}

	return c.JSON(goal)
}

func ToggleGoalCompletion(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)
	boardID, err := uuid.Parse(c.Params("boardId"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid board ID",
		})
	}

	position, err := strconv.Atoi(c.Params("position"))
	if err != nil || position < 0 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid position",
		})
	}

	var board models.Board
	if err := database.DB.First(&board, boardID).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Board not found",
		})
	}

	// Check access: owner or member
	if board.UserID != userID && !isBoardMember(boardID, userID) {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Board not found",
		})
	}

	maxPosition := board.GridSize*board.GridSize - 1
	if position > maxPosition {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid position for this board's grid size",
		})
	}

	var goal models.Goal
	if err := database.DB.Where("board_id = ? AND position = ?", boardID, position).First(&goal).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Goal not found",
		})
	}

	// Older app versions send no body and get a plain toggle
	var req models.ToggleGoalRequest
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&req); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "Invalid request body")
		}
	}

	if board.BoardType == "shared" {
		return toggleGoalForMember(c, board, goal, userID, position, req.Completed)
	}
	return toggleGoalPersonal(c, board, goal, userID, position, req.Completed)
}

// nextGoalStatus returns the requested state, or the next one when toggling.
func nextGoalStatus(current string, progress int, goalID uuid.UUID, requested *bool) string {
	if requested != nil {
		switch {
		case *requested:
			return "completed"
		case progress > 0:
			return "in_progress"
		default:
			return "not_started"
		}
	}

	if current == "completed" {
		return "not_started"
	}
	var milestoneCount int64
	database.DB.Model(&models.MiniGoal{}).Where("goal_id = ?", goalID).Count(&milestoneCount)
	if milestoneCount > 0 && current != "in_progress" {
		return "in_progress"
	}
	return "completed"
}

// votesRemaining returns how many approvals a goal still needs: never more than
// the board has members, and none on a board with a single member.
func votesRemaining(board models.Board, goalID uuid.UUID) int {
	if !board.RequireVotes {
		return 0
	}
	var memberCount, voteCount int64
	database.DB.Model(&models.BoardMember{}).Where("board_id = ?", board.ID).Count(&memberCount)
	if memberCount < 2 {
		return 0
	}
	database.DB.Model(&models.Vote{}).Where("goal_id = ?", goalID).Count(&voteCount)
	return max(0, min(board.VoteThreshold, int(memberCount))-int(voteCount))
}

// toggleGoalPersonal handles completion on personal boards.
func toggleGoalPersonal(c *fiber.Ctx, board models.Board, goal models.Goal, userID uuid.UUID, position int, requested *bool) error {
	boardID := board.ID

	wasCompleted := goal.Status == "completed"
	nextStatus := nextGoalStatus(goal.Status, goal.Progress, goal.ID, requested)
	isCompleted := nextStatus == "completed"
	now := time.Now()
	var completedAt *time.Time
	if isCompleted {
		completedAt = &now
		if wasCompleted {
			completedAt = goal.CompletedAt
		}
	}

	goal.Status = nextStatus
	goal.IsCompleted = isCompleted
	goal.CompletedAt = completedAt
	firstCompletion := isCompleted && goal.RewardedAt == nil
	if firstCompletion {
		goal.RewardedAt = &now
	}

	if err := database.DB.Save(&goal).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to toggle goal",
		})
	}

	gemsAwarded := 0
	milestones := []string{}
	if isCompleted && (!wasCompleted || firstCompletion) {
		gemsAwarded, milestones = calculateMilestonesAndGems(boardID, board.GridSize, position)
		if !firstCompletion {
			gemsAwarded = 0
		}
		awardGemsAndStreak(userID, gemsAwarded)
		createBlankReflection(goal.ID)
	}

	return c.JSON(fiber.Map{
		"goal":        goal,
		"gemsAwarded": gemsAwarded,
		"milestones":  milestones,
	})
}

// toggleGoalForMember handles goal toggling for shared boards using GoalMember pivot table.
func toggleGoalForMember(c *fiber.Ctx, board models.Board, goal models.Goal, userID uuid.UUID, position int, requested *bool) error {
	boardID := board.ID

	// Find or create GoalMember for this user
	gm := findOrInitGoalMember(goal.ID, userID)

	wasCompleted := gm.Status == "completed"
	nextStatus := nextGoalStatus(gm.Status, gm.Progress, goal.ID, requested)
	isCompleted := nextStatus == "completed"
	now := time.Now()
	var completedAt *time.Time
	if isCompleted {
		completedAt = &now
		if wasCompleted {
			completedAt = gm.CompletedAt
		}
	}

	if isCompleted && !wasCompleted {
		if remaining := votesRemaining(board, goal.ID); remaining > 0 {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error":       fmt.Sprintf("needs %d more vote(s) to complete", remaining),
				"votesNeeded": remaining,
			})
		}
	}

	gm.Status = nextStatus
	gm.IsCompleted = isCompleted
	gm.CompletedAt = completedAt
	firstCompletion := isCompleted && gm.RewardedAt == nil
	if firstCompletion {
		gm.RewardedAt = &now
	}

	if gm.ID == (uuid.UUID{}) {
		if err := database.DB.Create(&gm).Error; err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to toggle goal",
			})
		}
	} else {
		if err := database.DB.Unscoped().Save(&gm).Error; err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to toggle goal",
			})
		}
	}

	// Broadcast toggle to other members
	WS.Broadcast(boardID, userID, WSEvent{
		Type:    EventGoalUpdated,
		BoardID: boardID.String(),
		UserID:  userID.String(),
		Data:    goal,
	})

	gemsAwarded := 0
	milestones := []string{}
	if isCompleted && (!wasCompleted || firstCompletion) {
		// Calculate milestones from this user's GoalMember rows
		gemsAwarded, milestones = calculateMemberMilestones(boardID, board.GridSize, position, userID)
		if !firstCompletion {
			gemsAwarded = 0
		}
		awardGemsAndStreak(userID, gemsAwarded)
		createBlankReflection(goal.ID)

		// Log activity + notify other members
		goalTitle := ""
		if goal.Title != nil {
			goalTitle = *goal.Title
		}
		LogActivity(boardID, userID, "goal_completed", &goal.ID, map[string]interface{}{
			"goalTitle": goalTitle,
			"position":  goal.Position,
		})

		var completer models.User
		database.DB.First(&completer, userID)
		name := completer.DisplayName
		if name == "" {
			name = completer.Name
		}
		notifyBoardMembers(boardID, userID, "goal_completed",
			"Goal completed!",
			name+" completed \""+goalTitle+"\" on "+board.Title,
			map[string]interface{}{"boardId": boardID.String(), "goalId": goal.ID.String()},
		)

		WS.Broadcast(boardID, userID, WSEvent{
			Type:    EventGoalCompleted,
			BoardID: boardID.String(),
			UserID:  userID.String(),
			Data: map[string]interface{}{
				"goalTitle": goalTitle,
				"position":  goal.Position,
				"userName":  name,
			},
		})
	}

	// Return goal with this user's status overlaid
	goal.Status = gm.Status
	goal.IsCompleted = gm.IsCompleted
	goal.Progress = gm.Progress
	goal.CompletedAt = gm.CompletedAt

	return c.JSON(fiber.Map{
		"goal":        goal,
		"gemsAwarded": gemsAwarded,
		"milestones":  milestones,
	})
}

// findOrInitGoalMember returns the user's row for a goal, or a new unsaved one.
// Clearing a goal used to soft-delete these rows while the unique index still
// counted them, so a deleted row is revived instead of inserting a duplicate.
func findOrInitGoalMember(goalID, userID uuid.UUID) models.GoalMember {
	var gm models.GoalMember
	err := database.DB.Unscoped().Where("goal_id = ? AND user_id = ?", goalID, userID).First(&gm).Error
	if err != nil {
		return models.GoalMember{GoalID: goalID, UserID: userID, Status: "not_started"}
	}
	if gm.DeletedAt.Valid {
		gm.DeletedAt = gorm.DeletedAt{}
		gm.Status = "not_started"
	}
	return gm
}

// calculateMilestonesAndGems calculates milestones for personal boards using Goal.Status.
func calculateMilestonesAndGems(boardID uuid.UUID, gridSize, position int) (int, []string) {
	var boardGoals []models.Goal
	database.DB.Where("board_id = ?", boardID).Find(&boardGoals)

	completed := make(map[int]bool)
	for _, g := range boardGoals {
		if g.Status == "completed" {
			completed[g.Position] = true
		}
	}

	return checkMilestones(completed, gridSize, position)
}

// calculateMemberMilestones calculates milestones for shared boards using GoalMember rows.
func calculateMemberMilestones(boardID uuid.UUID, gridSize, position int, userID uuid.UUID) (int, []string) {
	// Get all goals for this board
	var boardGoals []models.Goal
	database.DB.Where("board_id = ?", boardID).Find(&boardGoals)

	goalIDs := make([]uuid.UUID, len(boardGoals))
	goalPositions := make(map[uuid.UUID]int)
	for i, g := range boardGoals {
		goalIDs[i] = g.ID
		goalPositions[g.ID] = g.Position
	}

	// Get this user's GoalMember rows
	var goalMembers []models.GoalMember
	database.DB.Where("goal_id IN ? AND user_id = ? AND is_completed = true", goalIDs, userID).Find(&goalMembers)

	completed := make(map[int]bool)
	for _, gm := range goalMembers {
		if pos, ok := goalPositions[gm.GoalID]; ok {
			completed[pos] = true
		}
	}

	return checkMilestones(completed, gridSize, position)
}

// checkMilestones checks row/col/diagonal/corner/blackout completion.
func checkMilestones(completed map[int]bool, gridSize, position int) (int, []string) {
	gemsAwarded := 0
	switch gridSize {
	case 3:
		gemsAwarded = 5
	case 7:
		gemsAwarded = 2
	default:
		gemsAwarded = 3
	}

	milestones := []string{}
	row := position / gridSize
	col := position % gridSize

	rowDone := true
	for c := 0; c < gridSize; c++ {
		if !completed[row*gridSize+c] {
			rowDone = false
			break
		}
	}
	if rowDone {
		milestones = append(milestones, "row")
		gemsAwarded += 10
	}

	colDone := true
	for r := 0; r < gridSize; r++ {
		if !completed[r*gridSize+col] {
			colDone = false
			break
		}
	}
	if colDone {
		milestones = append(milestones, "column")
		gemsAwarded += 10
	}

	if row == col {
		diagDone := true
		for i := 0; i < gridSize; i++ {
			if !completed[i*gridSize+i] {
				diagDone = false
				break
			}
		}
		if diagDone {
			milestones = append(milestones, "diagonal")
			gemsAwarded += 10
		}
	}

	if row+col == gridSize-1 {
		antiDone := true
		for i := 0; i < gridSize; i++ {
			if !completed[i*gridSize+(gridSize-1-i)] {
				antiDone = false
				break
			}
		}
		if antiDone {
			milestones = append(milestones, "anti-diagonal")
			gemsAwarded += 10
		}
	}

	corners := []int{0, gridSize - 1, (gridSize - 1) * gridSize, gridSize*gridSize - 1}
	cornersDone := true
	for _, p := range corners {
		if !completed[p] {
			cornersDone = false
			break
		}
	}
	if cornersDone {
		milestones = append(milestones, "corners")
		gemsAwarded += 15
	}

	if len(completed) == gridSize*gridSize {
		milestones = append(milestones, "blackout")
		gemsAwarded += 50
	}

	return gemsAwarded, milestones
}

// awardGemsAndStreak gives gems and updates streak for a user.
func awardGemsAndStreak(userID uuid.UUID, gemsAwarded int) {
	var user models.User
	if err := database.DB.First(&user, userID).Error; err != nil {
		return
	}
	user.TotalGems += gemsAwarded

	today := time.Now().Truncate(24 * time.Hour)
	if user.LastActiveDate != nil {
		lastActive := user.LastActiveDate.Truncate(24 * time.Hour)
		daysSince := int(today.Sub(lastActive).Hours() / 24)
		if daysSince == 1 {
			user.DailyStreak++
		} else if daysSince > 1 {
			user.DailyStreak = 1
		}
	} else {
		user.DailyStreak = 1
	}
	user.LastActiveDate = &today

	// Only these fields: writing the whole account could undo a password reset
	database.DB.Model(&user).Select("TotalGems", "DailyStreak", "LastActiveDate").Updates(&user)
}

// overlayMemberStatus replaces goal/mini-goal status fields with per-member
// values for shared boards. For personal boards this is a no-op.
func overlayMemberStatus(goals []models.Goal, boardType string, userID uuid.UUID) {
	if boardType != "shared" || len(goals) == 0 {
		return
	}

	// Collect goal IDs
	goalIDs := make([]uuid.UUID, len(goals))
	for i := range goals {
		goalIDs[i] = goals[i].ID
	}

	// Batch-load this user's GoalMember rows
	var goalMembers []models.GoalMember
	database.DB.Where("goal_id IN ? AND user_id = ?", goalIDs, userID).Find(&goalMembers)

	gmMap := make(map[uuid.UUID]*models.GoalMember)
	for i := range goalMembers {
		gmMap[goalMembers[i].GoalID] = &goalMembers[i]
	}

	// Batch-load completed counts per goal (how many members completed each)
	type countResult struct {
		GoalID uuid.UUID
		Count  int
	}
	var counts []countResult
	database.DB.Model(&models.GoalMember{}).
		Select("goal_id, COUNT(*) as count").
		Where("goal_id IN ? AND is_completed = true", goalIDs).
		Group("goal_id").
		Find(&counts)

	countMap := make(map[uuid.UUID]int)
	for _, cr := range counts {
		countMap[cr.GoalID] = cr.Count
	}

	// Collect all mini-goal IDs for batch loading
	var allMiniGoalIDs []uuid.UUID
	for i := range goals {
		for j := range goals[i].MiniGoals {
			allMiniGoalIDs = append(allMiniGoalIDs, goals[i].MiniGoals[j].ID)
		}
	}

	mgmMap := make(map[uuid.UUID]bool)
	if len(allMiniGoalIDs) > 0 {
		var miniGoalMembers []models.MiniGoalMember
		database.DB.Where("mini_goal_id IN ? AND user_id = ?", allMiniGoalIDs, userID).Find(&miniGoalMembers)
		for _, mgm := range miniGoalMembers {
			mgmMap[mgm.MiniGoalID] = mgm.IsComplete
		}
	}

	// Overlay per-member status onto each goal
	for i := range goals {
		gm, exists := gmMap[goals[i].ID]
		if exists {
			goals[i].Status = gm.Status
			goals[i].IsCompleted = gm.IsCompleted
			goals[i].Progress = gm.Progress
			goals[i].CompletedAt = gm.CompletedAt
		} else {
			// No member row yet — show as not started for this user
			goals[i].Status = "not_started"
			goals[i].IsCompleted = false
			goals[i].Progress = 0
			goals[i].CompletedAt = nil
		}

		goals[i].CompletedByCount = countMap[goals[i].ID]

		// Overlay mini-goal completion
		for j := range goals[i].MiniGoals {
			if complete, ok := mgmMap[goals[i].MiniGoals[j].ID]; ok {
				goals[i].MiniGoals[j].IsComplete = complete
			} else {
				goals[i].MiniGoals[j].IsComplete = false
			}
		}
	}
}

// GalleryItem is returned by the GET /api/gallery endpoint
type GalleryItem struct {
	MilestoneID string  `json:"milestoneId"`
	Title       string  `json:"title"`
	Label       string  `json:"label"`
	ImageURL    *string `json:"imageUrl"`
	IsComplete  bool    `json:"isComplete"`
	GoalTitle   string  `json:"goalTitle"`
	BoardTitle  string  `json:"boardTitle"`
	BoardID     string  `json:"boardId"`
	Position    int     `json:"position"`
	CreatedAt   string  `json:"createdAt"`
}

// GetGallery returns all milestones across all of the user's boards.
func GetGallery(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)

	// Fetch all boards the user owns or is a member of
	var boards []models.Board
	database.DB.Where("user_id = ?", userID).Find(&boards)

	// Also include shared boards the user is a member of
	var memberBoards []models.Board
	database.DB.
		Joins("JOIN board_members ON board_members.board_id = boards.id AND board_members.deleted_at IS NULL").
		Where("board_members.user_id = ? AND boards.user_id != ?", userID, userID).
		Find(&memberBoards)
	boards = append(boards, memberBoards...)

	if len(boards) == 0 {
		return c.JSON([]GalleryItem{})
	}

	boardMap := make(map[uuid.UUID]models.Board)
	for _, b := range boards {
		boardMap[b.ID] = b
	}
	personal, shared := boardIDsByType(boards)

	// Fetch all goals for those boards, on shared ones with this user's own progress
	var goals, sharedGoals []models.Goal
	if err := database.DB.Preload("MiniGoals").Where("board_id IN ?", personal).Find(&goals).Error; err != nil {
		return fmt.Errorf("load goals of personal boards: %w", err)
	}
	if err := database.DB.Preload("MiniGoals").Where("board_id IN ?", shared).Find(&sharedGoals).Error; err != nil {
		return fmt.Errorf("load goals of shared boards: %w", err)
	}
	overlayMemberStatus(sharedGoals, "shared", userID)
	goals = append(goals, sharedGoals...)

	if len(goals) == 0 {
		return c.JSON([]GalleryItem{})
	}

	goalIDs := make([]uuid.UUID, len(goals))
	goalMap := make(map[uuid.UUID]models.Goal)
	var miniGoals []models.MiniGoal
	for i, g := range goals {
		goalIDs[i] = g.ID
		goalMap[g.ID] = g
		miniGoals = append(miniGoals, g.MiniGoals...)
	}

	// Newest first
	slices.SortStableFunc(miniGoals, func(a, b models.MiniGoal) int { return b.CreatedAt.Compare(a.CreatedAt) })

	items := make([]GalleryItem, 0, len(miniGoals))
	for _, mg := range miniGoals {
		goal := goalMap[mg.GoalID]
		board := boardMap[goal.BoardID]
		goalTitle := ""
		if goal.Title != nil {
			goalTitle = *goal.Title
		}
		items = append(items, GalleryItem{
			MilestoneID: mg.ID.String(),
			Title:       mg.Title,
			ImageURL:    mg.ImageURL,
			IsComplete:  mg.IsComplete,
			GoalTitle:   goalTitle,
			BoardTitle:  board.Title,
			BoardID:     board.ID.String(),
			Position:    goal.Position,
			CreatedAt:   mg.CreatedAt.Format(time.RFC3339),
		})
	}

	// Include GoalMemory items (new multi-memory system)
	var memories []models.GoalMemory
	if len(goalIDs) > 0 {
		database.DB.Where("goal_id IN ?", goalIDs).Order("created_at DESC").Find(&memories)
	}
	goalsWithMemories := make(map[uuid.UUID]bool)
	for _, mem := range memories {
		goal := goalMap[mem.GoalID]
		board := boardMap[goal.BoardID]
		goalTitle := ""
		if goal.Title != nil {
			goalTitle = *goal.Title
		}
		imageURL := mem.ImageURL
		items = append(items, GalleryItem{
			MilestoneID: mem.ID.String(),
			Title:       goalTitle,
			Label:       mem.Label,
			ImageURL:    &imageURL,
			IsComplete:  goal.IsCompleted,
			GoalTitle:   goalTitle,
			BoardTitle:  board.Title,
			BoardID:     board.ID.String(),
			Position:    goal.Position,
			CreatedAt:   mem.CreatedAt.Format(time.RFC3339),
		})
		goalsWithMemories[mem.GoalID] = true
	}

	// Legacy fallback: goals with a direct imageUrl but no GoalMemory entries
	for _, goal := range goals {
		if goal.ImageURL == nil || *goal.ImageURL == "" || goalsWithMemories[goal.ID] {
			continue
		}
		board := boardMap[goal.BoardID]
		title := ""
		if goal.Title != nil {
			title = *goal.Title
		}
		items = append(items, GalleryItem{
			MilestoneID: goal.ID.String(),
			Title:       title,
			Label:       "",
			ImageURL:    goal.ImageURL,
			IsComplete:  goal.IsCompleted,
			GoalTitle:   title,
			BoardTitle:  board.Title,
			BoardID:     board.ID.String(),
			Position:    goal.Position,
			CreatedAt:   goal.UpdatedAt.Format(time.RFC3339),
		})
	}

	return c.JSON(items)
}
