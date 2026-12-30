package routes_test

import (
	"encoding/json"
	"io"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
)

// raw returns the response exactly as it is sent.
func (a *testAPI) raw(u testUser, method, path, body string) string {
	a.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+u.token)
	res, err := a.app.Test(req, 5000)
	if err != nil {
		a.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	sent, err := io.ReadAll(res.Body)
	if err != nil {
		a.t.Fatalf("%s %s: %v", method, path, err)
	}
	if res.StatusCode >= 300 {
		a.t.Fatalf("%s %s = %d %s", method, path, res.StatusCode, sent)
	}
	return string(sent)
}

// usersIn finds every "user" object in a response, however deep.
func usersIn(value any) []map[string]any {
	var found []map[string]any
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			found = append(found, usersIn(item)...)
		}
	case map[string]any:
		for key, item := range v {
			if user, ok := item.(map[string]any); ok && key == "user" {
				found = append(found, user)
			}
			found = append(found, usersIn(item)...)
		}
	}
	return found
}

func checkOnlyPublic(t *testing.T, what, sent string) {
	t.Helper()
	if strings.Contains(sent, "@example.com") {
		t.Errorf("%s has an email address: %s", what, sent)
	}
	var body any
	if err := json.Unmarshal([]byte(sent), &body); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	users := usersIn(body)
	if len(users) == 0 {
		t.Errorf("%s has no user to check: %s", what, sent)
	}
	want := []string{"avatarUrl", "bio", "displayName", "id", "name"}
	for _, user := range users {
		if got := slices.Sorted(maps.Keys(user)); !slices.Equal(got, want) {
			t.Errorf("%s shares %v, want %v", what, got, want)
		}
		if user["name"] != "owner" && user["name"] != "friend" {
			t.Errorf("%s lost the name: %v", what, user)
		}
	}
}

func TestMembersOnlySeeEachOthersPublicDetails(t *testing.T) {
	api := newTestAPI(t)
	owner, friend := api.user("owner"), api.user("friend")
	if err := database.DB.Model(&models.User{}).Where("id = ?", owner.id).Updates(map[string]any{
		"display_name": "Ow", "bio": "Hello", "avatar_url": photoHost + "me.jpg", "total_gems": 7, "last_active_date": time.Now(),
	}).Error; err != nil {
		t.Fatal(err)
	}
	board := api.board(owner, "shared")
	api.addMember(board, friend)
	goal := api.goal(owner, board, 0, "Read")
	at := "/api/goals/" + goal

	// What the server answers to the person who writes something
	for path, body := range map[string]string{
		"/comments": `{"text":"Hi"}`, "/perspectives": `{"text":"Nice"}`, "/votes": "", "/reactions": `{"type":"fire"}`,
	} {
		sent := api.raw(owner, "POST", at+path, body)
		if strings.Contains(sent, "@example.com") {
			t.Errorf("answer to POST %s has an email address: %s", path, sent)
		}
	}
	api.toggle(owner, board, 0)

	// What another member reads
	for _, path := range []string{
		at + "/comments", at + "/perspectives", at + "/votes", at + "/reactions",
		"/api/boards/" + board + "/activity", "/api/boards/" + board,
	} {
		checkOnlyPublic(t, path, api.raw(friend, "GET", path, ""))
	}
	for _, path := range []string{"/api/boards/" + board + "/members", "/api/boards/"} {
		if sent := api.raw(friend, "GET", path, ""); strings.Contains(sent, "@example.com") || !strings.Contains(sent, `"name":"owner"`) {
			t.Errorf("%s = %s", path, sent)
		}
	}

	comment := usersIn(api.list(friend, at+"/comments"))[0]
	for key, want := range map[string]string{
		"id": owner.id.String(), "name": "owner", "displayName": "Ow", "bio": "Hello", "avatarUrl": photoHost + "me.jpg",
	} {
		if comment[key] != want {
			t.Errorf("%s = %v, want %s", key, comment[key], want)
		}
	}
}

func TestPeopleStillGetAllTheirOwnDetails(t *testing.T) {
	api := newTestAPI(t)
	me := api.user("me")
	const signIn = `{"email":"new@example.com","password":"made-up-pass","name":"New"}`
	own := map[string]string{
		"GET /api/me": api.raw(me, "GET", "/api/me", ""),
		"PUT /api/me": api.raw(me, "PUT", "/api/me", `{"bio":"Hi"}`),
	}
	for _, path := range []string{"/api/auth/register", "/api/auth/login"} {
		var body struct{ User json.RawMessage }
		if err := json.Unmarshal([]byte(api.raw(me, "POST", path, signIn)), &body); err != nil {
			t.Fatal(err)
		}
		own[path] = string(body.User)
	}
	for what, sent := range own {
		var user map[string]any
		if err := json.Unmarshal([]byte(sent), &user); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		for _, key := range []string{"id", "email", "authProvider", "name", "displayName", "avatarUrl", "bio", "dailyStreak", "totalGems"} {
			if _, ok := user[key]; !ok {
				t.Errorf("%s no longer sends %s", what, key)
			}
		}
	}
}

func TestFormerMembersNoLongerGetTheBoardsPhotosAndGoals(t *testing.T) {
	for name, end := range map[string]func(api *testAPI, owner, member testUser, boardID string){
		"left": func(api *testAPI, _, member testUser, boardID string) {
			api.send(member, "POST", "/api/boards/"+boardID+"/leave", nil)
		},
		"removed": func(api *testAPI, owner, member testUser, boardID string) {
			api.send(owner, "DELETE", "/api/boards/"+boardID+"/members/"+member.id.String(), nil)
		},
		"blocked": func(api *testAPI, owner, member testUser, _ string) {
			api.send(owner, "POST", "/api/blocks", fiber.Map{"userId": member.id})
		},
	} {
		t.Run(name, func(t *testing.T) {
			api := newTestAPI(t)
			useFakeFiles(t)
			owner, member := api.user("owner"), api.user("member")
			boardID := api.board(owner, "shared")
			api.addMember(boardID, member)
			api.goal(owner, boardID, 0, "Run")
			api.send(owner, "PUT", "/api/boards/"+boardID+"/goals/0", fiber.Map{"imageUrl": photoHost + "run.jpg"})
			stepID := api.addMilestone(owner, boardID, 0)
			api.tick(owner, boardID, 0, stepID)
			api.tick(member, boardID, 0, stepID)
			// The lists of someone without any goals are always empty
			api.goal(member, api.board(member, "personal"), 0, "My own")
			// The goal and its milestone, in both lists
			check := func(who string, u testUser, want int) {
				t.Helper()
				for _, path := range []string{"/api/gallery", "/api/journal"} {
					if got := api.list(u, path); len(got) != want {
						t.Errorf("%s gets %d items from %s, want %d: %v", who, len(got), path, want, got)
					}
				}
			}

			check("a member", member, 2)
			end(api, owner, member, boardID)
			check("a former member", member, 0)
			check("the owner", owner, 2)
			api.addMember(boardID, member)
			check("a member who came back", member, 2)
		})
	}
}
