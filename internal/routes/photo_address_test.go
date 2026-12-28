package routes_test

import (
	"testing"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/models"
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
