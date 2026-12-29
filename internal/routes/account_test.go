package routes_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/arnold/bingoals-api/internal/services"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

const photoHost = "https://photos.test/"

// fakeFiles stands in for Cloudflare.
type fakeFiles struct {
	mu      sync.Mutex
	stored  map[string]string // the kind of file at each address
	deleted map[string]bool
	down    bool
	refuse  string // names with this in them can't be saved
}

func (f *fakeFiles) Put(_ context.Context, name, contentType string, _ []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse != "" && strings.Contains(name, f.refuse) {
		return photoHost + name, errors.New("storage is full")
	}
	f.stored[photoHost+name] = contentType
	return photoHost + name, nil
}

func (f *fakeFiles) Delete(_ context.Context, url string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errors.New("storage is down")
	}
	f.deleted[url] = true
	delete(f.stored, url)
	return nil
}

// kept is the kind of file stored at an address, or "" if there is none.
func (f *fakeFiles) kept(url string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stored[url]
}

func (f *fakeFiles) Owns(url string) bool {
	return len(url) > len(photoHost) && url[:len(photoHost)] == photoHost
}

func (f *fakeFiles) has(url string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deleted[url]
}

func useFakeFiles(t *testing.T) *fakeFiles {
	t.Helper()
	fake := &fakeFiles{stored: map[string]string{}, deleted: map[string]bool{}}
	previous := services.Files
	services.Files = fake
	t.Cleanup(func() { services.Files = previous })
	return fake
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Errorf("never happened: %s", what)
}

func create(t *testing.T, row any) {
	t.Helper()
	if err := database.DB.Create(row).Error; err != nil {
		t.Fatalf("create %T: %v", row, err)
	}
}

func rows(t *testing.T, model any, where string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := database.DB.Unscoped().Model(model).Where(where, args...).Count(&n).Error; err != nil {
		t.Fatalf("count %T: %v", model, err)
	}
	return n
}

func TestDeletingAnAccountRemovesEverythingOfThatPerson(t *testing.T) {
	api := newTestAPI(t)
	files := useFakeFiles(t)
	leaver, friend := api.user("leaver"), api.user("friend")

	// Their own shared board, with a photo, a step, an entry and a friend's comment.
	own := api.board(leaver, "shared")
	api.addMember(own, friend)
	ownGoal := uuid.MustParse(api.goal(leaver, own, 0, "Run a 5K"))
	api.do(friend, "POST", "/api/goals/"+ownGoal.String()+"/comments", fiber.Map{"text": "Nice"})
	api.do(leaver, "PUT", "/api/boards/"+own+"/goals/0/reflection", fiber.Map{"notes": "Private"})
	api.addMilestone(leaver, own, 0)
	create(t, &models.GoalMemory{GoalID: ownGoal, ImageURL: photoHost + "old.jpg"})
	create(t, &models.GoalMemory{GoalID: ownGoal, ImageURL: photoHost + "friend-elsewhere.jpg"})
	// A board they deleted earlier is only hidden, so it has to go too.
	hidden := api.board(leaver, "personal")
	api.goal(leaver, hidden, 0, "Secret")
	api.do(leaver, "DELETE", "/api/boards/"+hidden, nil)

	// The friend's board, where they left a comment, a look back and a photo.
	theirs := api.board(friend, "shared")
	api.addMember(theirs, leaver)
	goal := api.goal(friend, theirs, 0, "Read")
	goalID := uuid.MustParse(goal)
	api.do(leaver, "POST", "/api/goals/"+goal+"/comments", fiber.Map{"text": "Go you"})
	api.do(leaver, "POST", "/api/goals/"+goal+"/perspectives", fiber.Map{"text": "Fun"})
	api.do(leaver, "POST", "/api/goals/"+goal+"/votes", nil)
	api.toggle(leaver, theirs, 0)
	create(t, &models.Upload{UserID: leaver.id, URL: photoHost + "added.jpg"})
	create(t, &models.GoalMemory{GoalID: goalID, ImageURL: photoHost + "added.jpg", IsBoardImage: true})
	create(t, &models.Upload{UserID: friend.id, URL: photoHost + "friend-elsewhere.jpg"})
	create(t, &models.GoalMemory{GoalID: goalID, ImageURL: photoHost + "friend-elsewhere.jpg"})

	if status, body := api.do(leaver, "DELETE", "/api/me", nil); status != http.StatusNoContent {
		t.Fatalf("delete account = %d %v", status, body)
	}

	for _, left := range []struct {
		model any
		where string
	}{
		{&models.User{}, "id = ?"}, {&models.Board{}, "user_id = ?"}, {&models.BoardMember{}, "user_id = ?"},
		{&models.Comment{}, "user_id = ?"}, {&models.SharedReflection{}, "user_id = ?"}, {&models.Vote{}, "user_id = ?"},
		{&models.Activity{}, "user_id = ?"}, {&models.Notification{}, "user_id = ?"}, {&models.GoalMember{}, "user_id = ?"},
		{&models.Goal{}, "completed_by = ?"},
	} {
		if n := rows(t, left.model, left.where, leaver.id); n != 0 {
			t.Errorf("%T: %d rows left", left.model, n)
		}
	}
	for _, model := range []any{&models.Comment{}, &models.MiniGoal{}, &models.Reflection{}, &models.GoalMemory{}} {
		if n := rows(t, model, "goal_id = ?", ownGoal); n != 0 {
			t.Errorf("%T: %d rows left on the deleted board", model, n)
		}
	}
	if n := rows(t, &models.Goal{}, "title = ?", "Secret"); n != 0 {
		t.Error("a board deleted earlier kept its goals")
	}

	// The friend keeps their board, goal and photo, which now shows on the board.
	if status, _ := api.do(friend, "GET", "/api/boards/"+theirs, nil); status != http.StatusOK {
		t.Errorf("friend's board = %d", status)
	}
	var kept []models.GoalMemory
	database.DB.Where("goal_id = ?", goalID).Find(&kept)
	if len(kept) != 1 || kept[0].ImageURL != photoHost+"friend-elsewhere.jpg" || !kept[0].IsBoardImage {
		t.Errorf("friend's photos = %+v", kept)
	}

	eventually(t, "photo files deleted", func() bool {
		return files.has(photoHost+"added.jpg") && files.has(photoHost+"old.jpg") &&
			rows(t, &models.Upload{}, "user_id = ?", leaver.id) == 0
	})
	if files.has(photoHost + "friend-elsewhere.jpg") {
		t.Error("deleted a photo the friend still uses")
	}
}

func TestADeletedAccountCanNoLongerBeUsed(t *testing.T) {
	api := newTestAPI(t)
	useFakeFiles(t)
	leaver := api.user("leaver")
	api.do(leaver, "DELETE", "/api/me", nil)

	for _, call := range [][2]string{{"GET", "/api/me"}, {"POST", "/api/boards/"}, {"DELETE", "/api/me"}} {
		if status, _ := api.do(leaver, call[0], call[1], fiber.Map{"title": "Board", "gridSize": 3}); status != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", call[0], call[1], status)
		}
	}
	// The email is free again.
	status, body := api.do(testUser{}, "POST", "/api/auth/register",
		fiber.Map{"email": "leaver@example.com", "password": "long enough", "name": "Back"})
	if status != http.StatusCreated {
		t.Errorf("signing up again = %d %v", status, body)
	}
}

func TestPhotosAreDeletedLaterWhenStorageIsDown(t *testing.T) {
	api := newTestAPI(t)
	files := useFakeFiles(t)
	files.down = true
	leaver := api.user("leaver")
	create(t, &models.Upload{UserID: leaver.id, URL: photoHost + "me.jpg"})

	if status, _ := api.do(leaver, "DELETE", "/api/me", nil); status != http.StatusNoContent {
		t.Fatalf("delete account = %d", status)
	}
	time.Sleep(50 * time.Millisecond)
	files.mu.Lock()
	files.down = false
	files.mu.Unlock()

	services.DeleteUnwantedFiles()
	if !files.has(photoHost + "me.jpg") {
		t.Error("the photo was forgotten")
	}
}
