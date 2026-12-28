package handlers

import (
	"encoding/json"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/websocket/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/arnold/bingoals-api/internal/middleware"
)

// Event types sent over WebSocket
const (
	EventMemberJoined     = "member_joined"
	EventMemberLeft       = "member_left"
	EventGoalUpdated      = "goal_updated"
	EventGoalCompleted    = "goal_completed"
	EventBoardUpdated     = "board_updated"
	EventCommentAdded     = "comment_added"
	EventCommentDeleted   = "comment_deleted"
	EventVoteUpdated      = "vote_updated"
	EventPerspectiveAdded = "perspective_added"
)

// WSEvent is the JSON message sent to connected clients
type WSEvent struct {
	Type    string      `json:"type"`
	BoardID string      `json:"boardId"`
	UserID  string      `json:"userId"`
	Data    interface{} `json:"data,omitempty"`
}

// connection wraps a websocket connection with its user ID
type connection struct {
	conn    *websocket.Conn
	userID  uuid.UUID
	writeMu sync.Mutex // the library allows only one writer at a time
}

const writeTimeout = 5 * time.Second

func (c *connection) send(msg []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	return c.conn.WriteMessage(websocket.TextMessage, msg)
}

// Hub manages WebSocket connections per board
type Hub struct {
	mu    sync.RWMutex
	rooms map[uuid.UUID]map[*connection]bool // boardID -> set of connections
}

// Global hub instance
var WS = &Hub{
	rooms: make(map[uuid.UUID]map[*connection]bool),
}

// register adds a connection to a board room
func (h *Hub) register(boardID uuid.UUID, conn *connection) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rooms[boardID] == nil {
		h.rooms[boardID] = make(map[*connection]bool)
	}
	h.rooms[boardID][conn] = true
	log.Printf("WS register: user %s joined board %s (total: %d)", conn.userID, boardID, len(h.rooms[boardID]))
}

// unregister removes a connection from a board room
func (h *Hub) unregister(boardID uuid.UUID, conn *connection) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if conns, ok := h.rooms[boardID]; ok {
		delete(conns, conn)
		log.Printf("WS unregister: user %s left board %s (remaining: %d)", conn.userID, boardID, len(conns))
		if len(conns) == 0 {
			delete(h.rooms, boardID)
		}
	}
}

// Disconnect closes a user's connections to a board, e.g. once they leave it.
func (h *Hub) Disconnect(boardID, userID uuid.UUID) {
	for _, c := range h.connections(boardID) {
		if c.userID == userID {
			// Close does nothing on fasthttp's connections. Ending the read makes
			// HandleWebSocket return, which closes the connection.
			_ = c.conn.SetReadDeadline(time.Now())
			h.unregister(boardID, c)
		}
	}
}

// DisconnectUser closes a user's connections to every board.
func (h *Hub) DisconnectUser(userID uuid.UUID) {
	h.mu.RLock()
	boards := make([]uuid.UUID, 0, len(h.rooms))
	for boardID := range h.rooms {
		boards = append(boards, boardID)
	}
	h.mu.RUnlock()
	for _, boardID := range boards {
		h.Disconnect(boardID, userID)
	}
}

// DisconnectAll closes every connection to a board that no longer exists.
func (h *Hub) DisconnectAll(boardID uuid.UUID) {
	for _, c := range h.connections(boardID) {
		h.Disconnect(boardID, c.userID)
	}
}

// connections returns a snapshot, so slow clients never hold the hub's lock
func (h *Hub) connections(boardID uuid.UUID) []*connection {
	h.mu.RLock()
	defer h.mu.RUnlock()
	conns := make([]*connection, 0, len(h.rooms[boardID]))
	for c := range h.rooms[boardID] {
		conns = append(conns, c)
	}
	return conns
}

// Broadcast sends an event to all connections in a board room, excluding the sender
func (h *Hub) Broadcast(boardID uuid.UUID, excludeUserID uuid.UUID, event WSEvent) {
	conns := h.connections(boardID)
	if len(conns) == 0 {
		return
	}

	msg, err := json.Marshal(event)
	if err != nil {
		log.Printf("WS broadcast marshal error: %v", err)
		return
	}

	for _, c := range conns {
		// Don't send to the user who triggered the event
		if c.userID == excludeUserID {
			continue
		}
		if err := c.send(msg); err != nil {
			log.Printf("WS write error: %v", err)
		}
	}
}

// WebSocketUpgrade is the middleware that checks the upgrade request and validates JWT
func WebSocketUpgrade() fiber.Handler {
	return func(c *fiber.Ctx) error {
		if !websocket.IsWebSocketUpgrade(c) {
			return fiber.ErrUpgradeRequired
		}

		// Authenticate via query param: ?token=<jwt>
		tokenString := c.Query("token")
		if tokenString == "" {
			// Also check Authorization header for non-browser clients
			authHeader := c.Get("Authorization")
			tokenString = strings.TrimPrefix(authHeader, "Bearer ")
			if tokenString == authHeader {
				tokenString = ""
			}
		}

		if tokenString == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Missing authentication token",
			})
		}

		secret := os.Getenv("JWT_SECRET")

		token, err := jwt.ParseWithClaims(tokenString, &middleware.Claims{}, func(t *jwt.Token) (interface{}, error) {
			return []byte(secret), nil
		})
		if err != nil || !token.Valid {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Invalid or expired token",
			})
		}

		claims, ok := token.Claims.(*middleware.Claims)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Invalid token claims",
			})
		}

		if !middleware.SessionActive(claims) {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Your session has ended, please sign in again",
			})
		}

		c.Locals("userId", claims.UserID)
		c.Locals("claims", claims)
		return c.Next()
	}
}

// RequireBoardMember rejects the upgrade unless the user belongs to the board
func RequireBoardMember(c *fiber.Ctx) error {
	boardID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return fiber.NewError(fiber.StatusBadRequest, "Invalid board ID")
	}
	if !isBoardMember(boardID, middleware.GetUserID(c)) {
		return fiber.NewError(fiber.StatusNotFound, "Board not found")
	}
	return c.Next()
}

// HandleWebSocket handles a WebSocket connection for a specific board
func HandleWebSocket(c *websocket.Conn) {
	boardID, err := uuid.Parse(c.Params("id"))
	if err != nil {
		c.Close()
		return
	}

	userID, ok := c.Locals("userId").(uuid.UUID)
	if !ok {
		c.Close()
		return
	}

	conn := &connection{conn: c, userID: userID}
	WS.register(boardID, conn)
	defer WS.unregister(boardID, conn)

	// A password reset may have closed the others just before this one was added
	if claims, ok := c.Locals("claims").(*middleware.Claims); !ok || !middleware.SessionActive(claims) {
		return
	}

	// Keep connection alive — read messages (client sends pings/keepalives)
	for {
		_, _, err := c.ReadMessage()
		if err != nil {
			break
		}
	}
}
