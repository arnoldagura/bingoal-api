package handlers

import (
	"fmt"
	"sort"
	"time"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

// The journal shows the newest of each: at most this many from personal boards,
// and as many again from shared ones.
const (
	journalGoals      = 60
	journalMilestones = 40
)

// JournalEntry represents a single timeline item in the journal.
type JournalEntry struct {
	ID         string    `json:"id"`
	Type       string    `json:"type"` // goal_completed, milestone_reached, reflection_added
	GoalTitle  string    `json:"goalTitle"`
	BoardTitle string    `json:"boardTitle"`
	BoardID    string    `json:"boardId"`
	Content    string    `json:"content"`
	ImageURL   *string   `json:"imageUrl"`
	Timestamp  time.Time `json:"timestamp"`

	// How a finished goal looks on its board
	Stamp      *string `json:"stamp,omitempty"`
	BoardStamp *string `json:"boardStamp,omitempty"`
	Mood       *string `json:"mood,omitempty"`
	Icon       *string `json:"icon,omitempty"`
}

// GetJournal returns a chronological timeline of the user's goal activity.
func GetJournal(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)

	// Collect all board IDs the user owns or is a member of.
	var ownedIDs []uuid.UUID
	database.DB.Model(&models.Board{}).Where("user_id = ?", userID).Pluck("id", &ownedIDs)

	var memberIDs []uuid.UUID
	database.DB.Model(&models.BoardMember{}).Where("user_id = ?", userID).Pluck("board_id", &memberIDs)

	allBoardIDs := append(ownedIDs, memberIDs...)
	if len(allBoardIDs) == 0 {
		return c.JSON([]JournalEntry{})
	}

	// Build board title lookup.
	var boards []models.Board
	if err := database.DB.Where("id IN ?", allBoardIDs).Select("id, title, board_type, stamp").Find(&boards).Error; err != nil {
		return fmt.Errorf("load boards of the journal: %w", err)
	}
	boardTitle := map[string]string{}
	boardStamp := map[string]*string{}
	for _, b := range boards {
		boardTitle[b.ID.String()] = b.Title
		boardStamp[b.ID.String()] = b.Stamp
	}
	personal, shared := boardIDsByType(boards)

	// Fetch all goals for these boards (lightweight — no preloads yet).
	type goalRow struct {
		ID      uuid.UUID
		BoardID uuid.UUID
		Title   *string
	}
	var goalRows []goalRow
	database.DB.Model(&models.Goal{}).
		Where("board_id IN ?", allBoardIDs).
		Select("id, board_id, title").
		Scan(&goalRows)

	goalBoardID := map[string]uuid.UUID{}
	goalTitleMap := map[string]*string{}
	var allGoalIDs []uuid.UUID
	for _, g := range goalRows {
		goalBoardID[g.ID.String()] = g.BoardID
		goalTitleMap[g.ID.String()] = g.Title
		allGoalIDs = append(allGoalIDs, g.ID)
	}

	sharedGoals, sharedMiniGoals, err := finishedOnSharedBoards(shared, userID)
	if err != nil {
		return err
	}

	var entries []JournalEntry

	// ── 1. Completed goals ───────────────────────────────────────────────────
	var completedGoals []models.Goal
	database.DB.
		Preload("Memories").
		Where("board_id IN ? AND is_completed = true", personal).
		Order("completed_at DESC").
		Limit(journalGoals).
		Find(&completedGoals)

	for _, g := range append(completedGoals, sharedGoals...) {
		if g.Title == nil {
			continue
		}
		ts := g.UpdatedAt
		if g.CompletedAt != nil {
			ts = *g.CompletedAt
		}
		var imgURL *string
		if g.ImageURL != nil {
			imgURL = g.ImageURL
		}
		for _, m := range g.Memories {
			if m.IsBoardImage {
				url := m.ImageURL
				imgURL = &url
				break
			}
		}
		entries = append(entries, JournalEntry{
			ID:         "goal_" + g.ID.String(),
			Type:       "goal_completed",
			GoalTitle:  *g.Title,
			BoardTitle: boardTitle[g.BoardID.String()],
			BoardID:    g.BoardID.String(),
			ImageURL:   imgURL,
			Timestamp:  ts,
			Stamp:      g.Stamp,
			BoardStamp: boardStamp[g.BoardID.String()],
			Mood:       g.Mood,
			Icon:       g.Icon,
		})
	}

	// ── 2. Completed mini-goals (milestones) ────────────────────────────────
	if len(allGoalIDs) > 0 {
		var miniGoals []models.MiniGoal
		database.DB.
			Where("goal_id IN (?) AND is_complete = true",
				database.DB.Model(&models.Goal{}).Select("id").Where("board_id IN ?", personal)).
			Order("updated_at DESC").
			Limit(journalMilestones).
			Find(&miniGoals)

		for _, mg := range append(miniGoals, sharedMiniGoals...) {
			gid := mg.GoalID.String()
			bid := goalBoardID[gid]
			gt := ""
			if t := goalTitleMap[gid]; t != nil {
				gt = *t
			}
			entries = append(entries, JournalEntry{
				ID:         "mini_" + mg.ID.String(),
				Type:       "milestone_reached",
				GoalTitle:  gt,
				BoardTitle: boardTitle[bid.String()],
				BoardID:    bid.String(),
				Content:    mg.Title,
				Timestamp:  mg.UpdatedAt,
			})
		}
	}

	// ── 3. Reflections ───────────────────────────────────────────────────────
	if len(allGoalIDs) > 0 {
		var reflections []models.Reflection
		database.DB.
			Where("goal_id IN ? AND (reflection_answer IS NOT NULL OR victories IS NOT NULL OR notes IS NOT NULL)", allGoalIDs).
			Order("updated_at DESC").
			Limit(30).
			Find(&reflections)

		for _, r := range reflections {
			content := ""
			if r.ReflectionAnswer != nil {
				content = *r.ReflectionAnswer
			} else if r.Victories != nil {
				content = *r.Victories
			} else if r.Notes != nil {
				content = *r.Notes
			}
			if content == "" {
				continue
			}
			gid := r.GoalID.String()
			bid := goalBoardID[gid]
			gt := ""
			if t := goalTitleMap[gid]; t != nil {
				gt = *t
			}
			entries = append(entries, JournalEntry{
				ID:         "reflection_" + r.ID.String(),
				Type:       "reflection_added",
				GoalTitle:  gt,
				BoardTitle: boardTitle[bid.String()],
				BoardID:    bid.String(),
				Content:    content,
				Timestamp:  r.UpdatedAt,
			})
		}
	}

	// Sort newest first.
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Timestamp.After(entries[j].Timestamp)
	})

	if entries == nil {
		entries = []JournalEntry{}
	}
	return c.JSON(entries)
}

// finishedOnSharedBoards returns the newest goals and milestones this user
// finished on shared boards. Every member has their own progress there, so the
// date in their row takes the place of the one on the goal or milestone.
func finishedOnSharedBoards(boardIDs []uuid.UUID, userID uuid.UUID) ([]models.Goal, []models.MiniGoal, error) {
	var goals []models.Goal
	err := database.DB.
		Preload("Memories").
		Select("goals.*, gm.completed_at").
		Joins("JOIN goal_members gm ON gm.goal_id = goals.id AND gm.deleted_at IS NULL").
		Where("goals.board_id IN ? AND gm.user_id = ? AND gm.is_completed = true", boardIDs, userID).
		Order("gm.completed_at DESC").
		Limit(journalGoals).
		Find(&goals).Error
	if err != nil {
		return nil, nil, fmt.Errorf("load goals finished on shared boards: %w", err)
	}

	// A member's milestone row only changes when they tick it, so that is the date
	var miniGoals []models.MiniGoal
	err = database.DB.
		Select("mini_goals.*, mm.updated_at").
		Joins("JOIN mini_goal_members mm ON mm.mini_goal_id = mini_goals.id AND mm.deleted_at IS NULL").
		Where("mini_goals.goal_id IN (?) AND mm.user_id = ? AND mm.is_complete = true",
			database.DB.Model(&models.Goal{}).Select("id").Where("board_id IN ?", boardIDs), userID).
		Order("mm.updated_at DESC").
		Limit(journalMilestones).
		Find(&miniGoals).Error
	if err != nil {
		return nil, nil, fmt.Errorf("load milestones finished on shared boards: %w", err)
	}
	return goals, miniGoals, nil
}
