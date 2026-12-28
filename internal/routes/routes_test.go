package routes_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arnold/bingoals-api/internal/config"
	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/arnold/bingoals-api/internal/routes"
	"github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

type testAPI struct {
	t   *testing.T
	app *fiber.App
}

type testUser struct {
	id    uuid.UUID
	token string
}

func newTestAPI(t *testing.T) *testAPI {
	t.Helper()
	t.Setenv("JWT_SECRET", "test-only-secret")
	// Tests use a fresh SQLite file, or a throwaway Postgres database when
	// TEST_DATABASE_URL is set (its public schema is wiped for every test).
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = filepath.Join(t.TempDir(), "test.db") + "?_busy_timeout=5000&_journal_mode=WAL"
	}
	if err := database.Connect(&config.Config{DatabaseURL: dsn}); err != nil {
		t.Fatalf("connect: %v", err)
	}
	if strings.HasPrefix(dsn, "postgres") {
		if err := database.DB.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public").Error; err != nil {
			t.Fatalf("reset schema: %v", err)
		}
	}
	if err := database.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	app := routes.NewApp()
	routes.Setup(app)
	t.Cleanup(func() {
		if db, err := database.DB.DB(); err == nil {
			_ = db.Close()
		}
	})
	return &testAPI{t: t, app: app}
}

func (a *testAPI) user(name string) testUser {
	a.t.Helper()
	u := models.User{Email: name + "@example.com", Name: name}
	if err := database.DB.Create(&u).Error; err != nil {
		a.t.Fatalf("create user: %v", err)
	}
	token, err := middleware.GenerateToken(u.ID, u.Email)
	if err != nil {
		a.t.Fatalf("token: %v", err)
	}
	return testUser{id: u.ID, token: token}
}

func (a *testAPI) do(u testUser, method, path string, body any) (int, map[string]any) {
	a.t.Helper()
	payload, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+u.token)
	res, err := a.app.Test(req, 5000)
	if err != nil {
		a.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

func (a *testAPI) board(u testUser, boardType string) string {
	a.t.Helper()
	status, body := a.do(u, "POST", "/api/boards/", fiber.Map{"title": "Board", "gridSize": 3, "boardType": boardType})
	if status != http.StatusCreated {
		a.t.Fatalf("create board: %d %v", status, body)
	}
	return body["id"].(string)
}

func (a *testAPI) goal(u testUser, boardID string, position int, title string) string {
	a.t.Helper()
	status, body := a.do(u, "PUT", fmt.Sprintf("/api/boards/%s/goals/%d", boardID, position), fiber.Map{"title": title})
	if status != http.StatusOK {
		a.t.Fatalf("set goal: %d %v", status, body)
	}
	return body["id"].(string)
}

func (a *testAPI) addMember(boardID string, u testUser) {
	a.t.Helper()
	m := models.BoardMember{BoardID: uuid.MustParse(boardID), UserID: u.id, Role: "member"}
	if err := database.DB.Create(&m).Error; err != nil {
		a.t.Fatalf("add member: %v", err)
	}
}

func (a *testAPI) toggle(u testUser, boardID string, position int) (int, map[string]any) {
	a.t.Helper()
	return a.do(u, "POST", fmt.Sprintf("/api/boards/%s/goals/%d/toggle", boardID, position), nil)
}

func (a *testAPI) gems(u testUser) int {
	a.t.Helper()
	var user models.User
	if err := database.DB.First(&user, "id = ?", u.id).Error; err != nil {
		a.t.Fatalf("load user: %v", err)
	}
	return user.TotalGems
}

// listen serves the app on a real port, which WebSocket upgrades need.
func (a *testAPI) listen() string {
	a.t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		a.t.Fatalf("listen: %v", err)
	}
	go func() { _ = a.app.Listener(ln) }()
	a.t.Cleanup(func() { _ = a.app.ShutdownWithTimeout(time.Second) })
	return ln.Addr().String()
}

func dial(addr, boardID string, u testUser) (*websocket.Conn, int, error) {
	conn, res, err := websocket.DefaultDialer.Dial(fmt.Sprintf("ws://%s/ws/boards/%s?token=%s", addr, boardID, u.token), nil)
	status := 0
	if res != nil {
		status = res.StatusCode
	}
	return conn, status, err
}

func TestWebSocketRejectsNonMembers(t *testing.T) {
	api := newTestAPI(t)
	owner, member, outsider := api.user("owner"), api.user("member"), api.user("outsider")
	boardID := api.board(owner, "shared")
	api.addMember(boardID, member)
	addr := api.listen()

	if conn, status, err := dial(addr, boardID, outsider); err == nil {
		conn.Close()
		t.Error("outsider connected to a board they do not belong to")
	} else if status != http.StatusNotFound {
		t.Errorf("outsider status = %d, want 404", status)
	}

	conn, _, err := dial(addr, boardID, member)
	if err != nil {
		t.Fatalf("member could not connect: %v", err)
	}
	defer conn.Close()
	time.Sleep(100 * time.Millisecond)
	api.goal(owner, boardID, 0, "Run a 5K")
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Errorf("member did not receive the update: %v", err)
	}
}

func TestRemovedMemberStopsReceivingUpdates(t *testing.T) {
	api := newTestAPI(t)
	owner, member := api.user("owner"), api.user("member")
	boardID := api.board(owner, "shared")
	api.addMember(boardID, member)
	conn, _, err := dial(api.listen(), boardID, member)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	time.Sleep(100 * time.Millisecond)

	if status, _ := api.do(owner, "DELETE", fmt.Sprintf("/api/boards/%s/members/%s", boardID, member.id), nil); status != http.StatusNoContent {
		t.Fatalf("remove member status = %d", status)
	}
	api.goal(owner, boardID, 0, "After removal")

	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			// Running out of time means the connection was left open.
			if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				t.Fatal("removed member's connection was not closed")
			}
			return
		}
		if bytes.Contains(msg, []byte("After removal")) {
			t.Fatal("removed member still received board updates")
		}
	}
}

func TestConcurrentBroadcastsAreSafe(t *testing.T) {
	api := newTestAPI(t)
	owner, member := api.user("owner"), api.user("member")
	boardID := api.board(owner, "shared")
	api.addMember(boardID, member)
	for i := 0; i < 9; i++ {
		api.goal(owner, boardID, i, "Goal")
	}
	conn, _, err := dial(api.listen(), boardID, member)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	time.Sleep(100 * time.Millisecond)

	const updates = 45
	var wg sync.WaitGroup
	for i := 0; i < updates; i++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			api.do(owner, "PUT", fmt.Sprintf("/api/boards/%s/goals/%d", boardID, position), fiber.Map{"title": "Updated"})
		}(i % 9)
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for i := 0; i < updates; i++ {
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
	}
	wg.Wait()
}

func TestVotingUnlocksCompletion(t *testing.T) {
	api := newTestAPI(t)
	owner, member := api.user("owner"), api.user("member")
	boardID := api.board(owner, "shared")
	api.addMember(boardID, member)
	goalID := api.goal(owner, boardID, 0, "Run a 5K")
	api.do(owner, "PUT", "/api/boards/"+boardID, fiber.Map{"requireVotes": true, "voteThreshold": 1})

	if status, _ := api.toggle(owner, boardID, 0); status != http.StatusForbidden {
		t.Errorf("completing without votes = %d, want 403", status)
	}
	if status, body := api.do(member, "POST", "/api/goals/"+goalID+"/votes", nil); status != http.StatusCreated {
		t.Fatalf("vote = %d %v, want 201", status, body)
	}
	if status, body := api.toggle(owner, boardID, 0); status != http.StatusOK {
		t.Errorf("completing with enough votes = %d %v, want 200", status, body)
	}
}

func TestGemsAreAwardedOncePerGoal(t *testing.T) {
	for _, boardType := range []string{"personal", "shared"} {
		t.Run(boardType, func(t *testing.T) {
			api := newTestAPI(t)
			owner := api.user("owner")
			boardID := api.board(owner, boardType)
			api.goal(owner, boardID, 0, "Read 12 books")

			api.toggle(owner, boardID, 0)
			first := api.gems(owner)
			if first == 0 {
				t.Fatal("first completion awarded no gems")
			}
			for i := 0; i < 4; i++ {
				api.toggle(owner, boardID, 0)
			}
			api.goal(owner, boardID, 0, "")
			api.goal(owner, boardID, 0, "Same cell again")
			if status, body := api.toggle(owner, boardID, 0); status != http.StatusOK {
				t.Errorf("completing a cleared and refilled goal = %d %v, want 200", status, body)
			}
			if got := api.gems(owner); got != first {
				t.Errorf("gems = %d after repeating, want %d", got, first)
			}
		})
	}
}

func TestMilestonesOnInaccessibleGoalsReturnNotFound(t *testing.T) {
	api := newTestAPI(t)
	owner, outsider := api.user("owner"), api.user("outsider")
	boardID := api.board(owner, "personal")
	api.goal(owner, boardID, 0, "Private")

	for name, tc := range map[string]struct {
		user     testUser
		position int
	}{
		"outsider":     {outsider, 0},
		"missing goal": {owner, 8},
	} {
		t.Run(name, func(t *testing.T) {
			path := fmt.Sprintf("/api/boards/%s/goals/%d/mini-goals", boardID, tc.position)
			if status, _ := api.do(tc.user, "POST", path, fiber.Map{"title": "Step"}); status != http.StatusNotFound {
				t.Errorf("status = %d, want 404", status)
			}
		})
	}
}

func TestBoardListCountsOwnCompletionsOnSharedBoards(t *testing.T) {
	api := newTestAPI(t)
	owner, member := api.user("owner"), api.user("member")
	for i := 0; i < 2; i++ {
		boardID := api.board(owner, "shared")
		api.addMember(boardID, member)
		api.goal(owner, boardID, 0, "One")
		api.goal(owner, boardID, 4, "Two")
		api.toggle(owner, boardID, 4)
	}
	for _, tc := range []struct {
		user testUser
		want int
	}{{owner, 1}, {member, 0}} {
		req := httptest.NewRequest("GET", "/api/boards/", nil)
		req.Header.Set("Authorization", "Bearer "+tc.user.token)
		res, err := api.app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		var boards []models.BoardSummary
		if err := json.NewDecoder(res.Body).Decode(&boards); err != nil {
			t.Fatal(err)
		}
		if len(boards) != 2 {
			t.Fatalf("boards = %d, want 2", len(boards))
		}
		for _, b := range boards {
			if b.CompletedCount != tc.want || len(b.CompletedPositions) != tc.want {
				t.Errorf("completed = %d %v, want %d", b.CompletedCount, b.CompletedPositions, tc.want)
			}
		}
	}
}

func (a *testAPI) setCompleted(u testUser, boardID string, position int, completed bool) (int, map[string]any) {
	a.t.Helper()
	return a.do(u, "POST", fmt.Sprintf("/api/boards/%s/goals/%d/toggle", boardID, position), fiber.Map{"completed": completed})
}

func (a *testAPI) addMilestone(u testUser, boardID string, position int) string {
	a.t.Helper()
	status, body := a.do(u, "POST", fmt.Sprintf("/api/boards/%s/goals/%d/mini-goals", boardID, position), fiber.Map{"title": "Step"})
	if status != http.StatusCreated {
		a.t.Fatalf("add milestone: %d %v", status, body)
	}
	return body["id"].(string)
}

func TestSettingCompletionIsExplicitAndRepeatable(t *testing.T) {
	for _, boardType := range []string{"personal", "shared"} {
		t.Run(boardType, func(t *testing.T) {
			api := newTestAPI(t)
			owner := api.user("owner")
			boardID := api.board(owner, boardType)
			api.goal(owner, boardID, 0, "Goal with an unfinished milestone")
			api.addMilestone(owner, boardID, 0)

			for _, want := range []bool{true, true, false, false, true} {
				status, body := api.setCompleted(owner, boardID, 0, want)
				if status != http.StatusOK {
					t.Fatalf("status = %d %v", status, body)
				}
				if got := body["goal"].(map[string]any)["isCompleted"]; got != want {
					t.Errorf("isCompleted = %v, want %v", got, want)
				}
			}
		})
	}
}

func TestFinishingMilestonesEarnsGemsOnce(t *testing.T) {
	for _, boardType := range []string{"personal", "shared"} {
		t.Run(boardType, func(t *testing.T) {
			api := newTestAPI(t)
			owner := api.user("owner")
			boardID := api.board(owner, boardType)
			api.goal(owner, boardID, 0, "Goal")
			stepID := api.addMilestone(owner, boardID, 0)

			api.do(owner, "POST", fmt.Sprintf("/api/boards/%s/goals/0/mini-goals/%s/toggle", boardID, stepID), nil)
			_, body := api.setCompleted(owner, boardID, 0, true)
			if body["goal"].(map[string]any)["isCompleted"] != true {
				t.Error("confirming a goal finished by milestones un-completed it")
			}
			earned := api.gems(owner)
			if earned == 0 {
				t.Error("finishing by milestones earned no gems")
			}
			api.setCompleted(owner, boardID, 0, true)
			if got := api.gems(owner); got != earned {
				t.Errorf("gems = %d after confirming again, want %d", got, earned)
			}
		})
	}
}

func TestMilestonesDoNotBypassVoting(t *testing.T) {
	api := newTestAPI(t)
	owner, member := api.user("owner"), api.user("member")
	boardID := api.board(owner, "shared")
	api.addMember(boardID, member)
	api.goal(owner, boardID, 0, "Goal")
	stepID := api.addMilestone(owner, boardID, 0)
	api.do(owner, "PUT", "/api/boards/"+boardID, fiber.Map{"requireVotes": true, "voteThreshold": 1})

	api.do(owner, "POST", fmt.Sprintf("/api/boards/%s/goals/0/mini-goals/%s/toggle", boardID, stepID), nil)

	_, board := api.do(owner, "GET", "/api/boards/"+boardID, nil)
	goal := board["goals"].([]any)[0].(map[string]any)
	if goal["isCompleted"] == true {
		t.Error("goal completed through milestones without the required votes")
	}
}

func TestClearedGoalsAreNotCounted(t *testing.T) {
	api := newTestAPI(t)
	owner := api.user("owner")
	boardID := api.board(owner, "personal")
	api.goal(owner, boardID, 0, "Keep")
	api.goal(owner, boardID, 1, "Clear me")
	api.goal(owner, boardID, 1, "")

	req := httptest.NewRequest("GET", "/api/boards/", nil)
	req.Header.Set("Authorization", "Bearer "+owner.token)
	res, err := api.app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	var boards []models.BoardSummary
	if err := json.NewDecoder(res.Body).Decode(&boards); err != nil {
		t.Fatal(err)
	}
	if boards[0].GoalCount != 1 {
		t.Errorf("goalCount = %d, want 1", boards[0].GoalCount)
	}
}

func TestJournalWorksAfterSquareIsReused(t *testing.T) {
	api := newTestAPI(t)
	owner := api.user("owner")
	boardID := api.board(owner, "personal")
	journal := "/api/boards/" + boardID + "/goals/0/reflection"

	api.goal(owner, boardID, 0, "Old goal")
	if status, body := api.do(owner, "PUT", journal, fiber.Map{"notes": "old", "victories": "old win"}); status != http.StatusOK {
		t.Fatalf("first entry = %d %v, want 200", status, body)
	}
	api.goal(owner, boardID, 0, "")
	api.goal(owner, boardID, 0, "New goal")

	status, body := api.do(owner, "PUT", journal, fiber.Map{"notes": "new"})
	if status != http.StatusOK {
		t.Fatalf("entry on the reused square = %d %v, want 200", status, body)
	}
	if body["notes"] != "new" || body["victories"] != nil {
		t.Errorf("entry = %v, want only the new notes", body)
	}
}

func TestApprovalsNeededNeverExceedMembers(t *testing.T) {
	api := newTestAPI(t)
	owner, stays, leaves := api.user("owner"), api.user("stays"), api.user("leaves")
	boardID := api.board(owner, "shared")
	api.addMember(boardID, stays)
	api.addMember(boardID, leaves)
	goalID := api.goal(owner, boardID, 0, "Trip")
	api.do(owner, "PUT", "/api/boards/"+boardID, fiber.Map{"requireVotes": true, "voteThreshold": 3})
	if status, body := api.do(leaves, "POST", "/api/boards/"+boardID+"/leave", nil); status != http.StatusNoContent {
		t.Fatalf("leave = %d %v, want 204", status, body)
	}

	api.do(owner, "POST", "/api/goals/"+goalID+"/votes", nil)
	if status, body := api.toggle(owner, boardID, 0); status != http.StatusForbidden || body["votesNeeded"] != 1.0 {
		t.Errorf("with 1 of 2 members approving = %d %v, want 403 and 1 vote needed", status, body)
	}
	api.do(stays, "POST", "/api/goals/"+goalID+"/votes", nil)
	if status, body := api.toggle(owner, boardID, 0); status != http.StatusOK {
		t.Errorf("with every member approving = %d %v, want 200", status, body)
	}
}

func (a *testAPI) list(u testUser, path string) []any {
	a.t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Authorization", "Bearer "+u.token)
	res, err := a.app.Test(req, 5000)
	if err != nil {
		a.t.Fatalf("GET %s: %v", path, err)
	}
	defer res.Body.Close()
	var out []any
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode != http.StatusOK {
		a.t.Fatalf("GET %s = %d, %v", path, res.StatusCode, err)
	}
	return out
}

func TestClearedSquareStartsFresh(t *testing.T) {
	api := newTestAPI(t)
	owner, member := api.user("owner"), api.user("member")
	boardID := api.board(owner, "shared")
	api.addMember(boardID, member)
	oldID := api.goal(owner, boardID, 0, "Old goal")
	keptID := api.goal(owner, boardID, 1, "Untouched goal")
	api.do(owner, "PUT", "/api/boards/"+boardID, fiber.Map{"requireVotes": true, "voteThreshold": 1})

	lists := func(goalID string, position int) map[string]string {
		return map[string]string{
			"votes":        "/api/goals/" + goalID + "/votes",
			"comments":     "/api/goals/" + goalID + "/comments",
			"perspectives": "/api/goals/" + goalID + "/perspectives",
			"reactions":    "/api/goals/" + goalID + "/reactions",
			"photos":       fmt.Sprintf("/api/boards/%s/goals/%d/memories", boardID, position),
		}
	}
	bodies := map[string]fiber.Map{
		"votes":        {},
		"comments":     {"text": "Nice"},
		"perspectives": {"text": "Fun"},
		"reactions":    {"type": "fire"},
		"photos":       {"imageUrl": "https://example.com/a.jpg", "label": "Day 1"},
	}
	for position, goalID := range []string{oldID, keptID} {
		for name, path := range lists(goalID, position) {
			if status, body := api.do(member, "POST", path, bodies[name]); status >= 300 {
				t.Fatalf("add %s = %d %v", name, status, body)
			}
			if got := len(api.list(owner, path)); got != 1 {
				t.Fatalf("%s before clearing = %d, want 1", name, got)
			}
		}
	}

	api.goal(owner, boardID, 0, "")
	newID := api.goal(owner, boardID, 0, "New goal")

	for name, path := range lists(newID, 0) {
		if got := len(api.list(owner, path)); got != 0 {
			t.Errorf("%s on the reused square = %d, want 0", name, got)
		}
	}
	for name, path := range lists(keptID, 1) {
		if got := len(api.list(owner, path)); got != 1 {
			t.Errorf("%s on the other goal = %d, want 1", name, got)
		}
	}
	if status, _ := api.toggle(owner, boardID, 0); status != http.StatusForbidden {
		t.Errorf("completing the new goal without votes = %d, want 403", status)
	}
	if status, body := api.do(member, "POST", "/api/goals/"+newID+"/votes", nil); status != http.StatusCreated {
		t.Errorf("voting again after clearing = %d %v, want 201", status, body)
	}
}
