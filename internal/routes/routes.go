package routes

import (
	"strings"
	"time"

	"github.com/arnold/bingoals-api/internal/handlers"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/limiter"
	"github.com/gofiber/websocket/v2"
)

func Setup(app *fiber.App) {
	api := app.Group("/api")

	// Rate limit auth endpoints: 10 requests per minute per visitor
	authLimiter := limiter.New(limiter.Config{
		Max:          10,
		Expiration:   1 * time.Minute,
		KeyGenerator: visitorAddress,
		LimitReached: func(c *fiber.Ctx) error {
			return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{
				"error": "Too many requests, please try again later",
			})
		},
	})

	auth := api.Group("/auth", authLimiter)
	auth.Post("/register", handlers.Register)
	auth.Post("/login", handlers.Login)
	auth.Post("/google", handlers.GoogleLogin)
	auth.Post("/apple", handlers.AppleLogin)
	auth.Post("/forgot-password", handlers.ForgotPassword)
	auth.Post("/reset-password", handlers.ResetPassword)

	protected := api.Group("/", middleware.Protected())

	protected.Get("/me", handlers.GetMe)
	protected.Put("/me", handlers.UpdateProfile)
	protected.Delete("/me", handlers.DeleteAccount)
	protected.Get("/users/:id", handlers.GetUserProfile)

	boards := protected.Group("/boards")
	boards.Get("/", handlers.GetBoards)
	boards.Post("/", handlers.CreateBoard)
	boards.Get("/:id", handlers.GetBoard)
	boards.Put("/:id", handlers.UpdateBoard)
	boards.Delete("/:id", handlers.DeleteBoard)

	boards.Put("/:boardId/goals/:position", handlers.UpdateGoal)
	boards.Post("/:boardId/goals/:position/toggle", handlers.ToggleGoalCompletion)

	boards.Post("/:boardId/goals/:position/mini-goals", handlers.CreateMiniGoal)
	boards.Post("/:boardId/goals/:position/mini-goals/:miniGoalId/toggle", handlers.ToggleMiniGoal)
	boards.Put("/:boardId/goals/:position/mini-goals/:miniGoalId", handlers.UpdateMiniGoal)
	boards.Delete("/:boardId/goals/:position/mini-goals/:miniGoalId", handlers.DeleteMiniGoal)

	boards.Get("/:boardId/goals/:position/reflection", handlers.GetReflection)
	boards.Put("/:boardId/goals/:position/reflection", handlers.UpsertReflection)

	boards.Post("/:boardId/goals/:position/memories", handlers.CreateGoalMemory)
	boards.Get("/:boardId/goals/:position/memories", handlers.ListGoalMemories)
	boards.Patch("/:boardId/goals/:position/memories/:memoryId", handlers.UpdateGoalMemory)
	boards.Delete("/:boardId/goals/:position/memories/:memoryId", handlers.DeleteGoalMemory)

	// Board invites & members
	boards.Post("/:id/invites", handlers.CreateInvite)
	boards.Get("/:id/members", handlers.GetMembers)
	boards.Delete("/:id/members/:userId", handlers.RemoveMember)
	boards.Post("/:id/leave", handlers.LeaveBoard)

	// Board activity
	boards.Get("/:id/activity", handlers.GetBoardActivity)

	// Join board via invite code
	protected.Post("/invites/:code/join", handlers.JoinBoard)

	// Goal reactions
	goals := protected.Group("/goals")
	goals.Post("/:id/reactions", handlers.AddReaction)
	goals.Get("/:id/reactions", handlers.GetGoalReactions)
	goals.Post("/:id/comments", handlers.AddComment)
	goals.Get("/:id/comments", handlers.GetGoalComments)
	goals.Delete("/:id/comments/:commentId", handlers.DeleteComment)
	goals.Post("/:id/votes", handlers.ToggleVote)
	goals.Get("/:id/votes", handlers.GetGoalVotes)
	goals.Post("/:id/perspectives", handlers.UpsertPerspective)
	goals.Get("/:id/perspectives", handlers.GetPerspectives)

	// Notifications
	notifications := protected.Group("/notifications")
	notifications.Get("/", handlers.GetNotifications)
	notifications.Put("/:id/read", handlers.MarkNotificationRead)
	notifications.Post("/read-all", handlers.MarkAllRead)

	// Reporting and blocking on shared boards
	protected.Post("/reports", handlers.CreateReport)
	protected.Get("/blocks", handlers.GetBlocks)
	protected.Post("/blocks", handlers.CreateBlock)
	protected.Delete("/blocks/:userId", handlers.DeleteBlock)

	// Device token for push notifications
	protected.Post("/device-token", handlers.RegisterDeviceToken)

	// File upload
	protected.Post("/upload", handlers.UploadImage)

	// Vision Gallery — all milestones across user's boards
	protected.Get("/gallery", handlers.GetGallery)

	// Journal — chronological timeline of goals, milestones & reflections
	protected.Get("/journal", handlers.GetJournal)

	// WebSocket for real-time board updates
	app.Use("/ws", handlers.WebSocketUpgrade())
	app.Get("/ws/boards/:id", handlers.RequireBoardMember, websocket.New(handlers.HandleWebSocket))
}

// visitorAddress is the visitor's own address. On Render every request comes
// from its proxy, which always sets this header itself, so it can't be faked.
// X-Forwarded-For can.
func visitorAddress(c *fiber.Ctx) string {
	if address := c.Get("CF-Connecting-IP"); address != "" {
		return strings.Clone(address) // Fiber reuses the request's memory
	}
	return c.IP()
}
