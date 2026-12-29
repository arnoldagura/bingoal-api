package routes_test

import (
	"net/http"
	"testing"

	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
)

func TestReportingTellsTheAdmin(t *testing.T) {
	api := newTestAPI(t)
	t.Setenv("ADMIN_EMAIL", "admin@example.com")
	admin, owner, rude, outsider := api.user("admin"), api.user("owner"), api.user("rude"), api.user("outsider")
	board := api.board(owner, "shared")
	api.addMember(board, rude)
	goal := api.goal(owner, board, 0, "Read")
	_, comment := api.do(rude, "POST", "/api/goals/"+goal+"/comments", fiber.Map{"text": "Mean words"})
	report := fiber.Map{"kind": "comment", "boardId": board, "contentId": comment["id"]}

	if status, _ := api.do(outsider, "POST", "/api/reports", report); status != http.StatusNotFound {
		t.Errorf("outsider = %d, want 404", status)
	}
	for range 2 { // Asking twice is harmless.
		if status, body := api.do(owner, "POST", "/api/reports", report); status != http.StatusNoContent {
			t.Fatalf("report = %d %v", status, body)
		}
	}
	if n := rows(t, &models.Report{}, "target_user_id = ? AND content = ?", rude.id, "Mean words"); n != 1 {
		t.Errorf("reports saved = %d, want 1", n)
	}
	if n := rows(t, &models.Notification{}, "user_id = ? AND type = ?", admin.id, "report_received"); n != 1 {
		t.Errorf("admin notices = %d, want 1", n)
	}
}

func TestReportingPhotosPeopleAndLooksBack(t *testing.T) {
	api := newTestAPI(t)
	useFakeFiles(t)
	owner, rude := api.user("owner"), api.user("rude")
	board := api.board(owner, "shared")
	api.addMember(board, rude)
	goal := api.goal(owner, board, 0, "Read")
	create(t, &models.Upload{UserID: rude.id, URL: photoHost + "bad.jpg"})
	_, photo := api.do(rude, "POST", "/api/boards/"+board+"/goals/0/memories", fiber.Map{"imageUrl": photoHost + "bad.jpg"})
	_, look := api.do(rude, "POST", "/api/goals/"+goal+"/perspectives", fiber.Map{"text": "Hm"})

	for kind, id := range map[string]any{"photo": photo["id"], "perspective": look["id"], "member": rude.id} {
		if status, body := api.do(owner, "POST", "/api/reports", fiber.Map{"kind": kind, "boardId": board, "contentId": id}); status != http.StatusNoContent {
			t.Errorf("%s = %d %v", kind, status, body)
		}
		if n := rows(t, &models.Report{}, "kind = ? AND target_user_id = ?", kind, rude.id); n != 1 {
			t.Errorf("%s: saved %d", kind, n)
		}
	}
	for _, bad := range []fiber.Map{
		{"kind": "weather", "boardId": board, "contentId": rude.id},
		{"kind": "comment", "boardId": board, "contentId": look["id"]},
		{"kind": "comment", "boardId": "nope", "contentId": look["id"]},
	} {
		if status, _ := api.do(owner, "POST", "/api/reports", bad); status < 400 || status >= 500 {
			t.Errorf("%v = %d, want a 4xx", bad, status)
		}
	}
}

func TestBlockingHidesAPersonAndKeepsThemOut(t *testing.T) {
	api := newTestAPI(t)
	owner, rude, other := api.user("owner"), api.user("rude"), api.user("other")
	mine, shared := api.board(owner, "shared"), api.board(other, "shared")
	api.addMember(mine, rude)
	api.addMember(shared, rude)
	api.addMember(shared, owner)
	goal := api.goal(other, shared, 0, "Read")
	api.toggle(owner, shared, 0)
	say := func() {
		api.do(rude, "POST", "/api/goals/"+goal+"/comments", fiber.Map{"text": "Hm"})
		api.do(rude, "POST", "/api/goals/"+goal+"/perspectives", fiber.Map{"text": "Hm"})
	}
	say()

	if status, body := api.do(owner, "POST", "/api/blocks", fiber.Map{"userId": rude.id}); status != http.StatusNoContent {
		t.Fatalf("block = %d %v", status, body)
	}
	before := rows(t, &models.Notification{}, "user_id = ?", owner.id)
	say()

	for _, path := range []string{"/comments", "/perspectives"} {
		if seen := api.list(owner, "/api/goals/"+goal+path); len(seen) != 0 {
			t.Errorf("%s still shows %d", path, len(seen))
		}
		if seen := api.list(other, "/api/goals/"+goal+path); len(seen) == 0 {
			t.Errorf("%s hidden from someone who blocked nobody", path)
		}
	}
	_, activity := api.do(owner, "GET", "/api/boards/"+shared+"/activity", nil)
	for _, item := range activity["activities"].([]any) {
		if item.(map[string]any)["userId"] == rude.id.String() {
			t.Error("activity still shows the blocked person")
		}
	}
	if after := rows(t, &models.Notification{}, "user_id = ?", owner.id); after != before {
		t.Error("the blocked person still causes notifications")
	}
	if status, _ := api.do(rude, "GET", "/api/boards/"+mine, nil); status != http.StatusNotFound {
		t.Errorf("blocked person opens my board = %d, want 404", status)
	}
	_, invite := api.do(owner, "POST", "/api/boards/"+mine+"/invites", nil)
	join := "/api/invites/" + invite["inviteCode"].(string) + "/join"
	if status, _ := api.do(rude, "POST", join, nil); status != http.StatusNotFound {
		t.Errorf("blocked person joins again = %d, want 404", status)
	}

	if blocked := api.list(owner, "/api/blocks"); len(blocked) != 1 || blocked[0].(map[string]any)["name"] != "rude" {
		t.Errorf("blocked list = %v", blocked)
	}
	api.do(owner, "DELETE", "/api/blocks/"+rude.id.String(), nil)
	if seen := api.list(owner, "/api/goals/"+goal+"/comments"); len(seen) != 2 {
		t.Errorf("after unblocking, comments = %d, want 2", len(seen))
	}
	if status, _ := api.do(rude, "POST", join, nil); status != http.StatusOK {
		t.Errorf("unblocked person joins = %d, want 200", status)
	}
}

func TestOnlyPeopleYouShareABoardWithCanBeBlocked(t *testing.T) {
	api := newTestAPI(t)
	me, stranger := api.user("me"), api.user("stranger")
	for id, want := range map[string]int{me.id.String(): 400, stranger.id.String(): 404, "nope": 400} {
		if status, _ := api.do(me, "POST", "/api/blocks", fiber.Map{"userId": id}); status != want {
			t.Errorf("block %s = %d, want %d", id, status, want)
		}
	}
}

func TestHatefulWordsAreRefused(t *testing.T) {
	api := newTestAPI(t)
	useFakeFiles(t)
	owner := api.user("owner")
	board := api.board(owner, "shared")
	goal := api.goal(owner, board, 0, "Read")
	step := api.addMilestone(owner, board, 0)
	_, photo := api.do(owner, "POST", "/api/boards/"+board+"/goals/0/memories", fiber.Map{"imageUrl": photoHost + "a.jpg"})
	const bad = "you F4ggot!"
	at := "/api/boards/" + board

	for _, call := range []struct {
		method, path string
		body         fiber.Map
	}{
		{"POST", "/api/goals/" + goal + "/comments", fiber.Map{"text": bad}},
		{"POST", "/api/goals/" + goal + "/perspectives", fiber.Map{"text": bad}},
		{"PUT", "/api/me", fiber.Map{"displayName": bad}},
		{"PUT", "/api/me", fiber.Map{"bio": bad}},
		{"POST", "/api/boards/", fiber.Map{"title": bad, "gridSize": 3}},
		{"PUT", at, fiber.Map{"title": bad}},
		{"PUT", at + "/goals/1", fiber.Map{"title": bad}},
		{"POST", at + "/goals/0/mini-goals", fiber.Map{"title": bad}},
		{"PUT", at + "/goals/0/mini-goals/" + step, fiber.Map{"title": bad}},
		{"POST", at + "/goals/0/memories", fiber.Map{"imageUrl": photoHost + "b.jpg", "label": bad}},
		{"PATCH", at + "/goals/0/memories/" + photo["id"].(string), fiber.Map{"label": bad}},
	} {
		if status, _ := api.do(owner, call.method, call.path, call.body); status != http.StatusBadRequest {
			t.Errorf("%s %s = %d, want 400", call.method, call.path, status)
		}
	}
	// The private journal is nobody else's business.
	if status, _ := api.do(owner, "PUT", at+"/goals/0/reflection", fiber.Map{"notes": bad}); status != http.StatusOK {
		t.Errorf("journal = %d, want 200", status)
	}
}
