package routes_test

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

func march(day int) time.Time { return time.Date(2026, time.March, day, 12, 0, 0, 0, time.UTC) }

// send is do for a step that has to work.
func (a *testAPI) send(u testUser, method, path string, body any) map[string]any {
	a.t.Helper()
	status, answer := a.do(u, method, path, body)
	if status >= 300 {
		a.t.Fatalf("%s %s = %d %v", method, path, status, answer)
	}
	return answer
}

// tick changes a milestone. As the only one of its goal, it finishes that too.
func (a *testAPI) tick(u testUser, boardID string, position int, stepID string) {
	a.t.Helper()
	a.send(u, "POST", fmt.Sprintf("/api/boards/%s/goals/%d/mini-goals/%s/toggle", boardID, position, stepID), nil)
}

// setDates moves what someone finished to known dates, on a shared board only theirs.
func (a *testAPI) setDates(u testUser, boardType, goalID string, goal, step time.Time) {
	a.t.Helper()
	steps := database.DB.Model(&models.MiniGoal{}).Select("id").Where("goal_id = ?", goalID)
	goals, milestones := database.DB.Model(&models.Goal{}).Where("id = ?", goalID),
		database.DB.Model(&models.MiniGoal{}).Where("goal_id = ?", goalID)
	if boardType == "shared" {
		goals = database.DB.Model(&models.GoalMember{}).Where("goal_id = ? AND user_id = ?", goalID, u.id)
		milestones = database.DB.Model(&models.MiniGoalMember{}).Where("mini_goal_id IN (?) AND user_id = ?", steps, u.id)
	}
	if err := goals.UpdateColumn("completed_at", goal).Error; err != nil {
		a.t.Fatal(err)
	}
	if err := milestones.UpdateColumn("updated_at", step).Error; err != nil {
		a.t.Fatal(err)
	}
}

// journal lists someone's entries as the server orders them, such as
// "goal_completed Run 3" for 3 March.
func (a *testAPI) journal(u testUser) []string {
	a.t.Helper()
	lines := []string{}
	for _, item := range a.list(u, "/api/journal") {
		entry := item.(map[string]any)
		at, err := time.Parse(time.RFC3339, entry["timestamp"].(string))
		if err != nil {
			a.t.Fatal(err)
		}
		lines = append(lines, fmt.Sprintf("%s %s %d", entry["type"], entry["goalTitle"], at.UTC().Day()))
	}
	return lines
}

// gallery says for each photo whether it counts as done.
func (a *testAPI) gallery(u testUser) map[string]bool {
	a.t.Helper()
	done := map[string]bool{}
	for _, item := range a.list(u, "/api/gallery") {
		if photo, ok := item.(map[string]any)["imageUrl"].(string); ok {
			done[photo] = item.(map[string]any)["isComplete"].(bool)
		}
	}
	return done
}

func TestJournalAndGalleryShowWhatWasFinished(t *testing.T) {
	for _, boardType := range []string{"personal", "shared"} {
		t.Run(boardType, func(t *testing.T) {
			api := newTestAPI(t)
			useFakeFiles(t)
			me := api.user("me")
			boardID := api.board(me, boardType)
			goalID, stepID := api.goal(me, boardID, 0, "Run"), api.addMilestone(me, boardID, 0)
			openID, newerStepID := api.goal(me, boardID, 1, "Not finished"), api.addMilestone(me, boardID, 1)
			square := "/api/boards/" + boardID + "/goals/"
			api.send(me, "PUT", square+"0/mini-goals/"+stepID, fiber.Map{"imageUrl": photoHost + "step.jpg"})
			photo := api.send(me, "POST", square+"0/memories", fiber.Map{"imageUrl": photoHost + "run.jpg", "label": "Day 1"})
			api.send(me, "PUT", square+"1/mini-goals/"+newerStepID, fiber.Map{"imageUrl": photoHost + "newer-step.jpg"})
			api.send(me, "PUT", square+"1", fiber.Map{"imageUrl": photoHost + "open.jpg"})

			api.tick(me, boardID, 0, stepID)
			api.setDates(me, boardType, goalID, march(3), march(2))

			entry := func(id, kind, content string, image any, at time.Time) any {
				return map[string]any{"id": id, "type": kind, "goalTitle": "Run", "boardTitle": "Board", "boardId": boardID,
					"content": content, "imageUrl": image, "timestamp": at.Format(time.RFC3339)}
			}
			journal := api.list(me, "/api/journal")
			for _, item := range journal {
				at, _ := time.Parse(time.RFC3339, item.(map[string]any)["timestamp"].(string))
				item.(map[string]any)["timestamp"] = at.UTC().Format(time.RFC3339)
			}
			if want := []any{
				entry("goal_"+goalID, "goal_completed", "", photoHost+"run.jpg", march(3)),
				entry("mini_"+stepID, "milestone_reached", "Step", nil, march(2)),
			}; !reflect.DeepEqual(journal, want) {
				t.Errorf("journal = %v\nwant %v", journal, want)
			}

			picture := func(id any, title, label, image string, done bool, goal string, position float64) any {
				return map[string]any{"milestoneId": id, "title": title, "label": label, "imageUrl": photoHost + image, "isComplete": done,
					"goalTitle": goal, "boardTitle": "Board", "boardId": boardID, "position": position}
			}
			gallery := api.list(me, "/api/gallery")
			for _, item := range gallery {
				if _, err := time.Parse(time.RFC3339, item.(map[string]any)["createdAt"].(string)); err != nil {
					t.Error(err)
				}
				delete(item.(map[string]any), "createdAt")
			}
			if want := []any{
				picture(newerStepID, "Step", "", "newer-step.jpg", false, "Not finished", 1),
				picture(stepID, "Step", "", "step.jpg", true, "Run", 0),
				picture(photo["id"], "Run", "Day 1", "run.jpg", true, "Run", 0),
				picture(openID, "Not finished", "", "open.jpg", false, "Not finished", 1),
			}; !reflect.DeepEqual(gallery, want) {
				t.Errorf("gallery = %v\nwant %v", gallery, want)
			}
		})
	}
}

func TestJournalAndGalleryAreEachMembersOwn(t *testing.T) {
	api := newTestAPI(t)
	useFakeFiles(t)
	owner, member := api.user("owner"), api.user("member")
	boardID := api.board(owner, "shared")
	api.addMember(boardID, member)
	run, runStep := api.goal(owner, boardID, 0, "Run"), api.addMilestone(owner, boardID, 0)
	swim, read := api.goal(owner, boardID, 1, "Swim"), api.goal(owner, boardID, 2, "Read")
	api.goal(owner, boardID, 3, "Nobody")
	square := "/api/boards/" + boardID + "/goals/"
	api.send(owner, "PUT", square+"0/mini-goals/"+runStep, fiber.Map{"imageUrl": photoHost + "step.jpg"})
	api.send(owner, "POST", square+"0/memories", fiber.Map{"imageUrl": photoHost + "run.jpg"})
	api.send(owner, "PUT", square+"1", fiber.Map{"imageUrl": photoHost + "swim.jpg"})
	// The first shared boards marked the goal and milestone themselves, which says nothing about any member
	if err := database.DB.Model(&models.MiniGoal{}).Where("id = ?", api.addMilestone(owner, boardID, 3)).
		Updates(map[string]any{"is_complete": true, "image_url": photoHost + "nobody-step.jpg"}).Error; err != nil {
		t.Fatal(err)
	}
	api.send(owner, "PUT", square+"3", fiber.Map{"imageUrl": photoHost + "nobody.jpg", "isCompleted": true})

	api.tick(owner, boardID, 0, runStep)
	api.setCompleted(member, boardID, 1, true)
	api.setCompleted(owner, boardID, 2, true)
	api.setCompleted(member, boardID, 2, true)
	api.setDates(owner, "shared", run, march(3), march(2))
	api.setDates(member, "shared", swim, march(6), march(6))
	api.setDates(owner, "shared", read, march(5), march(5))
	api.setDates(member, "shared", read, march(4), march(4))

	for _, tc := range []struct {
		name    string
		user    testUser
		journal []string
		gallery map[string]bool
	}{
		{"owner", owner, []string{"goal_completed Read 5", "goal_completed Run 3", "milestone_reached Run 2"},
			map[string]bool{photoHost + "step.jpg": true, photoHost + "run.jpg": true, photoHost + "swim.jpg": false,
				photoHost + "nobody.jpg": false, photoHost + "nobody-step.jpg": false}},
		{"member", member, []string{"goal_completed Swim 6", "goal_completed Read 4"},
			map[string]bool{photoHost + "step.jpg": false, photoHost + "run.jpg": false, photoHost + "swim.jpg": true,
				photoHost + "nobody.jpg": false, photoHost + "nobody-step.jpg": false}},
	} {
		if got := api.journal(tc.user); !slices.Equal(got, tc.journal) {
			t.Errorf("%s's journal = %q, want %q", tc.name, got, tc.journal)
		}
		if got := api.gallery(tc.user); !maps.Equal(got, tc.gallery) {
			t.Errorf("%s's gallery = %v, want %v", tc.name, got, tc.gallery)
		}
	}
}

func TestSharedJournalLeavesOutWhatIsNoLongerFinished(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(api *testAPI, me testUser, boardID, stepID string)
		want   []string
	}{
		"milestone unticked": {func(api *testAPI, me testUser, boardID, stepID string) {
			api.tick(me, boardID, 0, stepID)
		}, []string{}},
		"goal undone": {func(api *testAPI, me testUser, boardID, _ string) {
			api.setCompleted(me, boardID, 0, false)
		}, []string{"milestone_reached Run 2"}},
		"milestone deleted": {func(api *testAPI, me testUser, boardID, stepID string) {
			api.send(me, "DELETE", "/api/boards/"+boardID+"/goals/0/mini-goals/"+stepID, nil)
		}, []string{"goal_completed Run 3"}},
		"square used again": {func(api *testAPI, me testUser, boardID, _ string) {
			api.goal(me, boardID, 0, "")
			api.goal(me, boardID, 0, "New goal")
		}, []string{}},
		"board deleted": {func(api *testAPI, me testUser, boardID, _ string) {
			api.send(me, "DELETE", "/api/boards/"+boardID, nil)
		}, []string{}},
		// Clearing a square used to hide these rows and leave them finished
		"hidden rows": {func(api *testAPI, me testUser, _, _ string) {
			for _, row := range []any{&models.GoalMember{}, &models.MiniGoalMember{}} {
				if err := database.DB.Where("user_id = ?", me.id).Delete(row).Error; err != nil {
					api.t.Fatal(err)
				}
			}
		}, []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			api := newTestAPI(t)
			me := api.user("me")
			boardID := api.board(me, "shared")
			goalID, stepID := api.goal(me, boardID, 0, "Run"), api.addMilestone(me, boardID, 0)
			api.tick(me, boardID, 0, stepID)
			api.setDates(me, "shared", goalID, march(3), march(2))
			if got, want := api.journal(me), []string{"goal_completed Run 3", "milestone_reached Run 2"}; !slices.Equal(got, want) {
				t.Fatalf("finished = %q, want %q", got, want)
			}

			tc.change(api, me, boardID, stepID)

			if got := api.journal(me); !slices.Equal(got, tc.want) {
				t.Errorf("afterwards = %q, want %q", got, tc.want)
			}
		})
	}
}

// The journal shows the newest 60 goals and 40 milestones of personal boards,
// and as many of shared ones, so neither pushes the other out.
func TestSharedBoardsDontShortenTheJournalOfPersonalOnes(t *testing.T) {
	api := newTestAPI(t)
	me := api.user("me")
	personal, shared := uuid.MustParse(api.board(me, "personal")), uuid.MustParse(api.board(me, "shared"))
	for i := range 61 {
		title, older, newer := fmt.Sprint("Goal ", i), march(1).Add(time.Duration(i)*time.Minute), march(2).Add(time.Duration(i)*time.Minute)
		mine := models.Goal{BoardID: personal, Position: i, Title: &title, IsCompleted: true, CompletedAt: &older}
		ours := models.Goal{BoardID: shared, Position: i, Title: &title}
		create(t, &mine)
		create(t, &ours)
		create(t, &models.GoalMember{GoalID: ours.ID, UserID: me.id, IsCompleted: true, CompletedAt: &newer})
		if i < 41 {
			step := models.MiniGoal{GoalID: ours.ID, Title: "Step"}
			create(t, &models.MiniGoal{GoalID: mine.ID, Title: "Step", IsComplete: true, UpdatedAt: older})
			create(t, &step)
			create(t, &models.MiniGoalMember{MiniGoalID: step.ID, UserID: me.id, IsComplete: true, UpdatedAt: newer})
		}
	}

	got := map[string]int{}
	for _, line := range api.journal(me) {
		var kind, word string
		var number, day int
		if _, err := fmt.Sscan(line, &kind, &word, &number, &day); err != nil {
			t.Fatal(err)
		}
		if number == 0 {
			t.Errorf("%q is the oldest, so it should be left out", line)
		}
		got[fmt.Sprint(kind, " ", day)]++
	}
	want := map[string]int{"goal_completed 1": 60, "goal_completed 2": 60, "milestone_reached 1": 40, "milestone_reached 2": 40}
	if !maps.Equal(got, want) {
		t.Errorf("entries = %v, want %v", got, want)
	}
}

// After an error the app keeps its saved copy, but a shorter list would replace it.
func TestJournalAndGalleryWithAFailingDatabase(t *testing.T) {
	for _, tc := range []struct{ path, boardType, table, column string }{
		{"/api/journal", "shared", "boards", "board_type"},
		{"/api/journal", "shared", "goal_members", "completed_at"},
		{"/api/journal", "shared", "mini_goal_members", "is_complete"},
		{"/api/gallery", "shared", "mini_goals", "goal_id"},
		{"/api/gallery", "personal", "mini_goals", "goal_id"},
	} {
		t.Run(tc.path+" "+tc.boardType+" "+tc.table, func(t *testing.T) {
			api := newTestAPI(t)
			me := api.user("me")
			api.goal(me, api.board(me, tc.boardType), 0, "Run")
			if err := database.DB.Exec("ALTER TABLE " + tc.table + " RENAME COLUMN " + tc.column + " TO gone").Error; err != nil {
				t.Fatal(err)
			}
			if status, answer := api.do(me, "GET", tc.path, nil); status != fiber.StatusInternalServerError {
				t.Errorf("answer = %d %v, want an error", status, answer)
			}
		})
	}
}
