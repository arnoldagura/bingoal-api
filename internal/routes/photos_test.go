package routes_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

// The server only looks at how a file begins.
var (
	avif = []byte("\x00\x00\x00\x1cftypavif\x00\x00\x00\x00avifmif1miaf")
	jpeg = []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00\x01")
)

func (a *testAPI) upload(u testUser, files map[string][]byte) (int, map[string]any) {
	a.t.Helper()
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	for field, data := range files {
		part, err := writer.CreateFormFile(field, "photo")
		if err != nil {
			a.t.Fatal(err)
		}
		_, _ = part.Write(data)
	}
	_ = writer.Close()
	req := httptest.NewRequest("POST", "/api/upload", &form)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+u.token)
	resp, err := a.app.Test(req, -1)
	if err != nil {
		a.t.Fatalf("upload: %v", err)
	}
	defer resp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body
}

func TestUploadSavesAPhotoAndItsSmallCopy(t *testing.T) {
	api := newTestAPI(t)
	files := useFakeFiles(t)
	ann := api.user("ann")

	status, body := api.upload(ann, map[string][]byte{"image": avif, "small": avif})
	url, _ := body["url"].(string)
	if status != http.StatusOK || !strings.HasSuffix(url, "-large.avif") {
		t.Fatalf("upload = %d %v", status, body)
	}
	small := strings.Replace(url, "-large.", "-small.", 1)
	if files.kept(url) != "image/avif" || files.kept(small) != "image/avif" {
		t.Errorf("stored %v", files.stored)
	}
	if n := rows(t, &models.Upload{}, "url = ? AND user_id = ? AND unwanted = ?", url, ann.id, false); n != 1 {
		t.Errorf("recorded %d times, want 1", n)
	}
}

func TestUploadStillTakesOnePhoto(t *testing.T) {
	api := newTestAPI(t)
	files := useFakeFiles(t)

	status, body := api.upload(api.user("ann"), map[string][]byte{"image": jpeg})
	url, _ := body["url"].(string)
	if status != http.StatusOK || !strings.HasSuffix(url, ".jpg") || strings.Contains(url, "-large") {
		t.Fatalf("upload = %d %v", status, body)
	}
	if len(files.stored) != 1 || files.kept(url) != "image/jpeg" {
		t.Errorf("stored %v", files.stored)
	}
}

func TestUploadRefusesWhatIsNotAPhoto(t *testing.T) {
	api := newTestAPI(t)
	files := useFakeFiles(t)
	ann := api.user("ann")

	for name, sent := range map[string]map[string][]byte{
		"nothing":             {},
		"only a small copy":   {"small": avif},
		"text":                {"image": []byte("hello, I am not a photo")},
		"a video":             {"image": []byte("\x00\x00\x00\x1cftypisom\x00\x00\x00\x00")},
		"text as small copy":  {"image": avif, "small": []byte("hello, I am not a photo")},
		"two different kinds": {"image": avif, "small": jpeg},
	} {
		if status, body := api.upload(ann, sent); status != http.StatusBadRequest || body["error"] == nil {
			t.Errorf("%s = %d %v, want 400", name, status, body)
		}
	}
	if len(files.stored) != 0 || rows(t, &models.Upload{}, "1 = 1") != 0 {
		t.Errorf("kept %v", files.stored)
	}
}

func TestAFailedUploadLeavesNothingBehind(t *testing.T) {
	for _, broken := range []string{"-large.", "-small."} {
		api := newTestAPI(t)
		files := useFakeFiles(t)
		files.refuse = broken
		if status, body := api.upload(api.user("ann"), map[string][]byte{"image": avif, "small": avif}); status != http.StatusInternalServerError {
			t.Errorf("%s failed: %d %v, want 500", broken, status, body)
		}
		if len(files.stored) != 0 || rows(t, &models.Upload{}, "1 = 1") != 0 {
			t.Errorf("%s failed: kept %v", broken, files.stored)
		}
	}
}

// photo is a stored photo with a small copy.
func (a *testAPI) photo(files *fakeFiles, u testUser) string {
	a.t.Helper()
	status, body := a.upload(u, map[string][]byte{"image": avif, "small": avif})
	url, _ := body["url"].(string)
	if status != http.StatusOK || files.kept(url) == "" {
		a.t.Fatalf("upload = %d %v", status, body)
	}
	return url
}

func TestRemovedPhotosLeaveStorage(t *testing.T) {
	api := newTestAPI(t)
	files := useFakeFiles(t)
	ann := api.user("ann")
	board := api.board(ann, "personal")
	api.goal(ann, board, 0, "Run a 5K")
	at := "/api/boards/" + board
	goal := at + "/goals/0"

	send := func(method, path string, body any) map[string]any {
		t.Helper()
		status, answer := api.do(ann, method, path, body)
		if status >= 300 {
			t.Fatalf("%s %s = %d %v", method, path, status, answer)
		}
		return answer
	}
	addPhoto := func() (string, string) {
		url := api.photo(files, ann)
		id, _ := send("POST", goal+"/memories", fiber.Map{"imageUrl": url})["id"].(string)
		return url, id
	}
	step := goal + "/mini-goals/" + api.addMilestone(ann, board, 0)

	for _, way := range []struct {
		name   string
		remove func() (gone []string)
	}{
		{"deleting a photo", func() []string {
			url, id := addPhoto()
			send("DELETE", goal+"/memories/"+id, nil)
			return []string{url}
		}},
		{"a new milestone photo", func() []string {
			old, new := api.photo(files, ann), api.photo(files, ann)
			send("PUT", step, fiber.Map{"imageUrl": old})
			send("PUT", step, fiber.Map{"imageUrl": new})
			return []string{old}
		}},
		{"deleting a milestone", func() []string {
			url := api.photo(files, ann)
			send("PUT", step, fiber.Map{"imageUrl": url})
			send("DELETE", step, nil)
			return []string{url}
		}},
		{"a new profile picture", func() []string {
			old, new := api.photo(files, ann), api.photo(files, ann)
			send("PUT", "/api/me", fiber.Map{"avatarUrl": old})
			send("PUT", "/api/me", fiber.Map{"avatarUrl": new})
			return []string{old}
		}},
		{"a new photo from the older app", func() []string {
			old, new := api.photo(files, ann), api.photo(files, ann)
			send("PUT", goal, fiber.Map{"imageUrl": old})
			send("PUT", goal, fiber.Map{"imageUrl": new})
			return []string{old}
		}},
		{"clearing a square", func() []string {
			url, _ := addPhoto()
			onGoal, onStep := api.photo(files, ann), api.photo(files, ann)
			send("PUT", goal, fiber.Map{"imageUrl": onGoal})
			send("PUT", goal+"/mini-goals/"+api.addMilestone(ann, board, 0), fiber.Map{"imageUrl": onStep})
			send("PUT", goal, fiber.Map{"title": ""})
			return []string{url, onGoal, onStep}
		}},
		{"deleting a board", func() []string {
			send("PUT", goal, fiber.Map{"title": "Read"})
			url, _ := addPhoto()
			onGoal, onStep := api.photo(files, ann), api.photo(files, ann)
			send("PUT", goal, fiber.Map{"imageUrl": onGoal})
			send("PUT", goal+"/mini-goals/"+api.addMilestone(ann, board, 0), fiber.Map{"imageUrl": onStep})
			send("DELETE", at, nil)
			return []string{url, onGoal, onStep}
		}},
	} {
		for _, url := range way.remove() {
			small := strings.Replace(url, "-large.", "-small.", 1)
			eventually(t, way.name+" removes both files", func() bool {
				return files.kept(url) == "" && files.kept(small) == "" && rows(t, &models.Upload{}, "url = ?", url) == 0
			})
		}
	}
	// Only the new profile picture is left; the new milestone photo went with its milestone.
	var me models.User
	database.DB.First(&me, ann.id)
	if len(files.stored) != 2 || files.kept(me.AvatarURL) == "" {
		t.Errorf("left in storage: %v", files.stored)
	}
}

func TestPhotosStillNeededStay(t *testing.T) {
	api := newTestAPI(t)
	files := useFakeFiles(t)
	owner, rude := api.user("owner"), api.user("rude")
	board := api.board(owner, "shared")
	api.addMember(board, rude)
	goalID := uuid.MustParse(api.goal(owner, board, 0, "Read"))
	memories := "/api/boards/" + board + "/goals/0/memories"
	add := func(u testUser, url string) string {
		_, photo := api.do(u, "POST", memories, fiber.Map{"imageUrl": url})
		id, _ := photo["id"].(string)
		return id
	}

	// On a goal twice, and removed once.
	twice := api.photo(files, owner)
	add(owner, twice)
	api.do(owner, "DELETE", memories+"/"+add(owner, twice), nil)

	// Reported, and then deleted by the one who sent it.
	bad := api.photo(files, rude)
	id := add(rude, bad)
	if status, body := api.do(owner, "POST", "/api/reports", fiber.Map{"kind": "photo", "boardId": board, "contentId": id}); status != http.StatusNoContent {
		t.Fatalf("report = %d %v", status, body)
	}
	api.do(rude, "DELETE", memories+"/"+id, nil)

	// The same with a reported profile picture.
	face := api.photo(files, rude)
	api.do(rude, "PUT", "/api/me", fiber.Map{"avatarUrl": face})
	api.do(owner, "POST", "/api/reports", fiber.Map{"kind": "member", "boardId": board, "contentId": rude.id})
	api.do(rude, "PUT", "/api/me", fiber.Map{"avatarUrl": ""})

	// The small copy of a friend's photo, removed by someone who guessed its address.
	// The server refuses those now, but one could have been saved before.
	first, second := api.photo(files, owner), api.photo(files, owner)
	add(owner, first)
	add(owner, second)
	small := func(url string) string { return strings.Replace(url, "-large.", "-small.", 1) }
	guessed := models.GoalMemory{GoalID: goalID, ImageURL: small(first)}
	create(t, &guessed)
	if status, body := api.do(rude, "DELETE", memories+"/"+guessed.ID.String(), nil); status != http.StatusNoContent {
		t.Fatalf("delete the guessed photo = %d %v", status, body)
	}
	// Another one on a board that goes with their account, below.
	own := api.board(rude, "personal")
	create(t, &models.GoalMemory{GoalID: uuid.MustParse(api.goal(rude, own, 0, "Mischief")), ImageURL: small(second)})

	// This one really goes, so the others had their chance too.
	last := api.photo(files, owner)
	api.do(owner, "DELETE", memories+"/"+add(owner, last), nil)
	eventually(t, "an unused photo is removed", func() bool { return files.kept(last) == "" })
	for name, url := range map[string]string{"used twice": twice, "reported": bad, "reported face": face, "a friend's small": small(first)} {
		if files.kept(url) == "" {
			t.Errorf("%s photo was removed", name)
		}
	}

	if status, _ := api.do(rude, "DELETE", "/api/me", nil); status != http.StatusNoContent {
		t.Fatalf("delete account = %d", status)
	}
	eventually(t, "a deleted account's photos are removed, reported or not", func() bool {
		return files.kept(bad) == "" && files.kept(face) == "" &&
			files.kept(small(face)) == ""
	})
	for _, url := range []string{first, small(first), second, small(second)} {
		if files.kept(url) == "" {
			t.Errorf("deleting an account removed a friend's photo %s", url)
		}
	}
}
