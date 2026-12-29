package routes_test

import (
	"net/http"
	"testing"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

func TestMovePhotosToANewAddress(t *testing.T) {
	a := newTestAPI(t)
	ana := a.user("ana")
	const old, now = "https://pub-1.r2.dev", "https://photos.example.com"
	goalID, boardID := uuid.New(), uuid.MustParse(a.board(ana, "personal"))
	oldPhoto, google := old+"/a.jpg", "https://lh3.googleusercontent.com/a.jpg"

	for _, row := range []any{
		&models.Upload{URL: old + "/a.jpg", UserID: ana.id},
		&models.Goal{ID: goalID, BoardID: boardID, ImageURL: &oldPhoto},
		&models.MiniGoal{GoalID: goalID, ImageURL: &oldPhoto},
		&models.MiniGoal{GoalID: goalID, ImageURL: &google},
		&models.MiniGoal{GoalID: goalID},
		&models.GoalMemory{GoalID: goalID, ImageURL: old + "/hidden.jpg"},
	} {
		if err := database.DB.Create(row).Error; err != nil {
			t.Fatalf("create %T: %v", row, err)
		}
	}
	database.DB.Model(&models.User{}).Where("id = ?", ana.id).UpdateColumn("avatar_url", old+"/me.jpg")
	database.DB.Where("goal_id = ?", goalID).Delete(&models.GoalMemory{})

	count := func(model any, column, value string) (n int64) {
		t.Helper()
		if err := database.DB.Unscoped().Model(model).Where(column+" = ?", value).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Nothing set, or nothing to move to: nothing changes.
	for _, pair := range [][2]string{{"", now}, {old, ""}, {old, old + "/"}} {
		if err := database.MovePhotos(pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
	}
	if count(&models.Upload{}, "url", oldPhoto) != 1 {
		t.Fatal("photos moved without both addresses")
	}

	// Runs at every start, so twice has to be fine, with or without a slash.
	for _, from := range []string{old + "/", old} {
		if err := database.MovePhotos(from, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []struct {
		model         any
		column, value string
	}{
		{&models.Upload{}, "url", now + "/a.jpg"},
		{&models.Goal{}, "image_url", now + "/a.jpg"},
		{&models.MiniGoal{}, "image_url", now + "/a.jpg"},
		{&models.MiniGoal{}, "image_url", google},
		{&models.GoalMemory{}, "image_url", now + "/hidden.jpg"},
		{&models.User{}, "avatar_url", now + "/me.jpg"},
	} {
		if n := count(want.model, want.column, want.value); n != 1 {
			t.Errorf("%T with %s: got %d, want 1", want.model, want.value, n)
		}
	}
	if n := count(&models.Upload{}, "url", oldPhoto); n != 0 {
		t.Errorf("%d uploads still have the old address", n)
	}
}

// Everyone on a shared board loads these addresses, so they have to be ours.
// Both tests use the rule of the real storage, which needs no network.
func TestOnlyOurOwnPhotosAreAccepted(t *testing.T) {
	a := newTestAPI(t)
	t.Setenv("CF_R2_PUBLIC_URL", "https://photos.example.com")
	ana := a.user("ana")
	board := a.board(ana, "shared")
	a.goal(ana, board, 0, "Read")
	goals := "/api/boards/" + board + "/goals/"
	places := []struct{ method, path, field string }{
		{"PUT", goals + "0", "imageUrl"},
		{"PUT", goals + "1", "imageUrl"}, // an empty square
		{"PUT", goals + "0/mini-goals/" + a.addMilestone(ana, board, 0), "imageUrl"},
		{"POST", goals + "0/memories", "imageUrl"},
		{"PUT", "/api/me", "avatarUrl"},
	}

	for _, place := range places {
		for _, url := range []string{
			"https://example.net/a.jpg",
			"https://photos.example.com.example.net/a.jpg", // these two only look like ours
			"https://photos.example.com@example.net/a.jpg",
			"http://photos.example.com/a.jpg",
			"https://photos.example.com/a-small.avif", // a small copy
			"https://photos.example.com/a%2Dsmall.avif",
			"https://photos.example.com/a-small.avif#.",
			"https://photos.example.com/a-large.avif?x", // our photo, but not as we gave it out
			"a.jpg",
		} {
			status, body := a.do(ana, place.method, place.path, fiber.Map{place.field: url})
			if status != http.StatusBadRequest || body["error"] == nil {
				t.Errorf("%s %s with %s = %d, want 400 and a message", place.method, place.path, url, status)
			}
		}
	}
	if n := rows(t, &models.Goal{}, "image_url IS NOT NULL") + rows(t, &models.MiniGoal{}, "image_url IS NOT NULL") +
		rows(t, &models.GoalMemory{}, "1 = 1") + rows(t, &models.User{}, "avatar_url <> ''"); n != 0 {
		t.Errorf("%d refused addresses were saved", n)
	}

	for _, place := range places {
		status, body := a.do(ana, place.method, place.path, fiber.Map{place.field: "https://photos.example.com/a-large.avif"})
		if status >= 300 {
			t.Errorf("%s %s with our own photo = %d %v", place.method, place.path, status, body)
		}
	}
}

// Older apps may send a whole goal or profile back, with whatever is saved there.
func TestASavedPhotoAddressCanBeSentBack(t *testing.T) {
	a := newTestAPI(t)
	t.Setenv("CF_R2_PUBLIC_URL", "https://photos.example.com")
	ana := a.user("ana")
	board := a.board(ana, "personal")
	goalID, stepID := a.goal(ana, board, 0, "Read"), a.addMilestone(ana, board, 0)
	goal := "/api/boards/" + board + "/goals/0"
	const saved = "https://lh3.googleusercontent.com/a.jpg"

	for _, place := range []struct {
		model                   any
		id, column, path, field string
	}{
		{&models.Goal{}, goalID, "image_url", goal, "imageUrl"},
		{&models.MiniGoal{}, stepID, "image_url", goal + "/mini-goals/" + stepID, "imageUrl"},
		{&models.User{}, ana.id.String(), "avatar_url", "/api/me", "avatarUrl"},
	} {
		if err := database.DB.Model(place.model).Where("id = ?", place.id).UpdateColumn(place.column, saved).Error; err != nil {
			t.Fatal(err)
		}
		for _, try := range []struct {
			what, url string
			want      int
		}{
			{"sending it back", saved, http.StatusOK},
			{"removing it", "", http.StatusOK},
			{"using it again", saved, http.StatusBadRequest},
		} {
			if status, body := a.do(ana, "PUT", place.path, fiber.Map{place.field: try.url}); status != try.want {
				t.Errorf("%s: %s = %d %v, want %d", place.path, try.what, status, body, try.want)
			}
		}
	}
}
