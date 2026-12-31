package routes_test

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

// The emoji both apps offer, and ones that are written in unusual ways: skin
// tones, several pictures joined into one, flags, keycaps, and newer ones.
var emoji = strings.Fields(`🏆 ⭐ 🔥 🎯 💪 📚 🎨 🏃 💰 🧘 ✈️ 🎵 💡 🌱 ❤️ 🎉 🏠 🍎 ⚡ 🌟 🎓 💼 🏋️ 🧠 🌍 📝 🔑 🎭 🚀 👑
	🦔 👍🏽 🏃🏽‍♀️‍➡️ 👩🏽‍❤️‍💋‍👨🏿 👨‍👩‍👧‍👦 🇵🇭 🏴󠁧󠁢󠁥󠁮󠁧󠁿 🏳️‍🌈 1️⃣ #️⃣ ™️ ‼️ ⁉️ ℹ️ 〰️ 〽️ ㊗️ 🅰️ ↔️ ☺️ ✔️ ❌ 🫩 🪾`)

// Text that isn't one emoji. Letters in circles and squares can spell a word.
var notEmoji = []string{"abc", "a", "1488", "1", "🦔🦔", "🦔 ", " 🦔", "🦔a", "🅽🅸🅲🅴", "ⓝⓘⓒⓔ", "🇳🇮🇨🇪", "の", "!", "\u200d", "\u0000",
	"ⓕ\u200dⓐ\u200dⓖ", "🅵\u200d🅰\u200d🅶", "🇫\u200d🇦\u200d🇬", "🦔\U000E0066\U000E0061\U000E0067",
	"<b>", "https://example.com/a.png", strings.Repeat("👩\u200d", 20) + "👩"}

// look returns what the server has saved for a board and its first square.
func (a *testAPI) look(u testUser, boardID string) (board, goal, icon any) {
	a.t.Helper()
	saved := a.send(u, "GET", "/api/boards/"+boardID, nil)
	first := saved["goals"].([]any)[0].(map[string]any)
	return saved["stamp"], first["stamp"], first["icon"]
}

func TestStampsAreKept(t *testing.T) {
	stamps := []string{"photo", "ink", "star", "heart", "clover", "smiley", "tick", "cross", "date", ""}
	for _, one := range emoji {
		stamps = append(stamps, "emoji:"+one)
	}
	for boardType, stamps := range map[string][]string{
		"shared":   stamps,
		"personal": append(stamps, "draw:10,20", "draw:0,0 250,250 7,130;60,60 61,62", "draw:"+strings.Repeat("100,100 ", 499)+"1,1"),
	} {
		t.Run(boardType, func(t *testing.T) {
			api := newTestAPI(t)
			me := api.user("me")
			boardID := api.board(me, boardType)
			api.goal(me, boardID, 0, "Run")
			if board, goal, _ := api.look(me, boardID); board != nil || goal != nil {
				t.Errorf("stamps at first = %v and %v, want none", board, goal)
			}
			for _, stamp := range stamps {
				api.send(me, "PUT", "/api/boards/"+boardID+"/goals/0", fiber.Map{"stamp": stamp})
				api.send(me, "PUT", "/api/boards/"+boardID, fiber.Map{"stamp": stamp})
				// Changing something else leaves the stamp alone
				api.send(me, "PUT", "/api/boards/"+boardID+"/goals/0", fiber.Map{"title": "Run"})
				api.send(me, "PUT", "/api/boards/"+boardID, fiber.Map{"title": "Board"})
				if board, goal, _ := api.look(me, boardID); board != stamp || goal != stamp {
					t.Errorf("saved = %v and %v, want %q", board, goal, stamp)
				}
			}
		})
	}
}

func TestUnknownStampsAreRefused(t *testing.T) {
	refused := map[string][]string{
		"personal": {"sun", "Star", "star ", "emoji:", "draw:", "draw:1", "draw:1,2,3", "draw:1,2 ", "draw:1,2;", "draw:;1,2", "draw:a,b",
			"draw:-1,2", "draw:1.5,2", "draw:1000,2", "draw:1,2\n", "draw:" + strings.Repeat("100,100 ", 499) + "1,10"},
		"shared": {"draw:10,20 30,40", "sun"},
	}
	for _, text := range notEmoji {
		refused["shared"] = append(refused["shared"], "emoji:"+text, text)
	}
	for boardType, stamps := range refused {
		t.Run(boardType, func(t *testing.T) {
			api := newTestAPI(t)
			me := api.user("me")
			boardID := api.board(me, boardType)
			api.goal(me, boardID, 0, "Run")
			for _, path := range []string{"/api/boards/" + boardID, "/api/boards/" + boardID + "/goals/0"} {
				api.send(me, "PUT", path, fiber.Map{"stamp": "star"})
				for _, stamp := range stamps {
					status, answer := api.do(me, "PUT", path, fiber.Map{"stamp": stamp, "title": "Changed"})
					if message, _ := answer["error"].(string); status != http.StatusBadRequest || message == "" {
						t.Errorf("%.40q = %d %v, want it refused", stamp, status, answer)
					}
				}
			}
			saved := api.send(me, "GET", "/api/boards/"+boardID, nil)
			goal := saved["goals"].([]any)[0].(map[string]any)
			if saved["stamp"] != "star" || goal["stamp"] != "star" || saved["title"] != "Board" || goal["title"] != "Run" {
				t.Errorf("a refused stamp changed something: %v", saved)
			}
		})
	}
}

func TestOnlyTheOwnerChoosesTheStampOfASharedBoard(t *testing.T) {
	api := newTestAPI(t)
	owner, member, stranger := api.user("owner"), api.user("member"), api.user("stranger")
	boardID := api.board(owner, "shared")
	api.addMember(boardID, member)
	api.goal(owner, boardID, 0, "Run")
	api.send(owner, "PUT", "/api/boards/"+boardID, fiber.Map{"stamp": "heart"})

	for name, u := range map[string]testUser{"member": member, "stranger": stranger} {
		if status, _ := api.do(u, "PUT", "/api/boards/"+boardID, fiber.Map{"stamp": "cross"}); status != http.StatusNotFound {
			t.Errorf("%s changed the board's stamp: %d", name, status)
		}
	}
	if status, _ := api.do(stranger, "PUT", "/api/boards/"+boardID+"/goals/0", fiber.Map{"stamp": "cross"}); status != http.StatusNotFound {
		t.Errorf("a stranger changed a goal's stamp: %d", status)
	}
	// A goal looks the same to everyone on the board, like its ink
	api.send(member, "PUT", "/api/boards/"+boardID+"/goals/0", fiber.Map{"stamp": "clover"})
	if board, goal, _ := api.look(owner, boardID); board != "heart" || goal != "clover" {
		t.Errorf("stamps = %v and %v, want heart and clover", board, goal)
	}
}

func TestAClearedSquareLosesItsStamp(t *testing.T) {
	api := newTestAPI(t)
	me := api.user("me")
	boardID := api.board(me, "personal")
	api.goal(me, boardID, 0, "Run")
	api.send(me, "PUT", "/api/boards/"+boardID, fiber.Map{"stamp": "heart"})
	api.send(me, "PUT", "/api/boards/"+boardID+"/goals/0", fiber.Map{"stamp": "draw:1,2 3,4"})

	api.goal(me, boardID, 0, "")
	api.goal(me, boardID, 0, "Swim")

	if board, goal, _ := api.look(me, boardID); goal != nil || board != "heart" {
		t.Errorf("stamps = %v and %v, want heart and none", board, goal)
	}
}

// Everyone on a shared board sees the emoji of a goal, so it can't hold text.
func TestIconIsOneEmoji(t *testing.T) {
	api := newTestAPI(t)
	me := api.user("me")
	boardID := api.board(me, "shared")
	goalID := api.goal(me, boardID, 0, "Run")
	square := "/api/boards/" + boardID + "/goals/0"

	for _, icon := range append(emoji, "") {
		api.send(me, "PUT", square, fiber.Map{"icon": icon})
		if _, _, saved := api.look(me, boardID); saved != icon {
			t.Errorf("icon = %v, want %q", saved, icon)
		}
	}
	api.send(me, "PUT", square, fiber.Map{"icon": "🦔"})
	for _, icon := range notEmoji {
		if status, _ := api.do(me, "PUT", square, fiber.Map{"icon": icon}); status != http.StatusBadRequest {
			t.Errorf("%.40q = %d, want it refused", icon, status)
		}
	}
	if _, _, saved := api.look(me, boardID); saved != "🦔" {
		t.Errorf("a refused icon was saved: %v", saved)
	}

	// Whatever a goal already has doesn't get in the way of other changes
	if err := database.DB.Model(&models.Goal{}).Where("id = ?", goalID).Update("icon", "old text").Error; err != nil {
		t.Fatal(err)
	}
	api.send(me, "PUT", square, fiber.Map{"title": "Run far", "icon": "old text"})
}

func TestJournalTellsHowAFinishedGoalLooks(t *testing.T) {
	for _, boardType := range []string{"personal", "shared"} {
		t.Run(boardType, func(t *testing.T) {
			api := newTestAPI(t)
			me := api.user("me")
			plain, stamped := api.board(me, boardType), api.board(me, boardType)
			api.send(me, "PUT", "/api/boards/"+stamped, fiber.Map{"stamp": "heart"})
			api.goal(me, plain, 0, "Plain")
			for position, look := range map[int]fiber.Map{
				0: {"title": "Board's stamp"},
				1: {"title": "Own stamp", "stamp": "star", "mood": "sage", "icon": "🔥"},
			} {
				api.send(me, "PUT", fmt.Sprintf("/api/boards/%s/goals/%d", stamped, position), look)
			}
			step := api.addMilestone(me, stamped, 1)
			api.tick(me, stamped, 1, step)
			api.setCompleted(me, stamped, 0, true)
			api.setCompleted(me, plain, 0, true)

			got := map[string]map[string]any{}
			for _, item := range api.list(me, "/api/journal") {
				entry, look := item.(map[string]any), map[string]any{}
				for _, field := range []string{"stamp", "boardStamp", "mood", "icon"} {
					if value, ok := entry[field]; ok {
						look[field] = value
					}
				}
				got[fmt.Sprint(entry["type"], " ", entry["goalTitle"])] = look
			}
			want := map[string]map[string]any{
				"goal_completed Plain":         {},
				"goal_completed Board's stamp": {"boardStamp": "heart"},
				"goal_completed Own stamp":     {"boardStamp": "heart", "stamp": "star", "mood": "sage", "icon": "🔥"},
				"milestone_reached Own stamp":  {},
			}
			if !maps.EqualFunc(got, want, maps.Equal) {
				t.Errorf("looks = %v\nwant %v", got, want)
			}
		})
	}
}

// Someone who joins a shared board sees the stamps the others chose, live too.
func TestAStampReachesTheOthersOnASharedBoard(t *testing.T) {
	api := newTestAPI(t)
	owner, member := api.user("owner"), api.user("member")
	boardID := api.board(owner, "shared")
	api.addMember(boardID, member)
	api.goal(owner, boardID, 0, "Run")
	conn, _, err := dial(api.listen(), boardID, member)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))

	api.send(owner, "PUT", "/api/boards/"+boardID+"/goals/0", fiber.Map{"stamp": "clover"})

	for {
		var event struct {
			Type    string
			BoardID uuid.UUID
			Data    map[string]any
		}
		if err := conn.ReadJSON(&event); err != nil {
			t.Fatalf("no news of the stamp: %v", err)
		}
		if event.Type == "goal_updated" {
			if event.BoardID.String() != boardID || event.Data["stamp"] != "clover" {
				t.Errorf("news = %+v, want the clover", event)
			}
			return
		}
	}
}

// Drawings are allowed on personal boards because nobody else sees them.
func TestNobodyJoinsAPersonalBoard(t *testing.T) {
	api := newTestAPI(t)
	owner, other := api.user("owner"), api.user("other")
	boardID := api.board(owner, "personal")
	if status, _ := api.do(owner, "POST", "/api/boards/"+boardID+"/invites", nil); status != http.StatusBadRequest {
		t.Errorf("inviting = %d, want 400", status)
	}
	invite := models.BoardInvite{BoardID: uuid.MustParse(boardID), InviterID: owner.id}
	if err := database.DB.Create(&invite).Error; err != nil {
		t.Fatal(err)
	}
	if status, _ := api.do(other, "POST", "/api/invites/"+invite.InviteCode+"/join", nil); status != http.StatusNotFound {
		t.Errorf("joining with an old code = %d, want 404", status)
	}
}
