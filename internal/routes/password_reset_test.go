package routes_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/arnold/bingoals-api/internal/routes"
	"github.com/arnold/bingoals-api/internal/services"
	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
)

const (
	oldPassword = "old-password"
	newPassword = "new-password"
)

// fakeMail keeps emails instead of sending them.
type fakeMail struct {
	mu   sync.Mutex
	sent []string // "address\ntext"
	down bool
	lost int // emails that failed to go out
}

func (f *fakeMail) Send(_ context.Context, to, _, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		f.lost++
		return errors.New("email is down")
	}
	f.sent = append(f.sent, to+"\n"+text)
	return nil
}

func (f *fakeMail) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

func (f *fakeMail) failed() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lost
}

func (f *fakeMail) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sent[len(f.sent)-1]
}

func useFakeMail(t *testing.T) *fakeMail {
	t.Helper()
	fake, previous := &fakeMail{}, services.Mail
	services.Mail = fake
	t.Cleanup(func() { services.Mail = previous })
	return fake
}

// auth calls a sign-in path on a fresh app, so the limit of 10 calls a minute
// per address doesn't get in the way.
func (a *testAPI) auth(path string, body fiber.Map) (int, map[string]any) {
	a.t.Helper()
	app := routes.NewApp()
	routes.Setup(app)
	return (&testAPI{t: a.t, app: app}).do(testUser{}, "POST", "/api/auth/"+path, body)
}

// register makes an account with a password.
func (a *testAPI) register(email string) testUser {
	a.t.Helper()
	status, body := a.auth("register", fiber.Map{"email": email, "password": oldPassword, "name": "Anna"})
	if status != http.StatusCreated {
		a.t.Fatalf("register: %d %v", status, body)
	}
	var user models.User
	if err := database.DB.Order("created_at DESC").First(&user).Error; err != nil {
		a.t.Fatal(err)
	}
	return testUser{id: user.ID, token: body["token"].(string)}
}

var codePattern = regexp.MustCompile(`\b\d{6}\b`)

// askCode asks for a code and returns the one in the email.
func (a *testAPI) askCode(mail *fakeMail, email string) string {
	a.t.Helper()
	before := mail.count()
	if status, body := a.auth("forgot-password", fiber.Map{"email": email}); status != http.StatusOK {
		a.t.Fatalf("forgot-password: %d %v", status, body)
	}
	eventually(a.t, "the code is emailed", func() bool { return mail.count() > before })
	return codePattern.FindString(mail.last())
}

func (a *testAPI) reset(email, code, password string) (int, map[string]any) {
	a.t.Helper()
	return a.auth("reset-password", fiber.Map{"email": email, "code": code, "password": password})
}

func (a *testAPI) canSignIn(email, password string) bool {
	a.t.Helper()
	status, _ := a.auth("login", fiber.Map{"email": email, "password": password})
	return status == http.StatusOK
}

// changeReset edits the reset row, e.g. to let time pass.
func changeReset(t *testing.T, u testUser, values map[string]any) {
	t.Helper()
	if err := database.DB.Model(&models.PasswordReset{}).Where("user_id = ?", u.id).UpdateColumns(values).Error; err != nil {
		t.Fatal(err)
	}
}

func ago(d time.Duration) time.Time { return time.Now().UTC().Add(-d) }

func wrongCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func expectRefused(t *testing.T, what string, status int, body map[string]any) {
	t.Helper()
	if status != http.StatusBadRequest || body["error"] != "That code is wrong or has expired" {
		t.Errorf("%s: %d %v, want the wrong-code answer", what, status, body)
	}
}

func TestResettingAPasswordSignsInWithTheNewOne(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	user := api.register("anna@example.com")

	code := api.askCode(mail, " Anna@Example.com ")
	if !strings.HasPrefix(mail.last(), "anna@example.com\n") {
		t.Errorf("sent to the wrong address: %q", mail.last())
	}
	status, body := api.reset("anna@example.com", code, newPassword)
	if status != http.StatusOK {
		t.Fatalf("reset: %d %v", status, body)
	}
	if status, me := api.do(testUser{token: body["token"].(string)}, "GET", "/api/me", nil); status != http.StatusOK || me["id"] != user.id.String() {
		t.Errorf("new session: %d %v", status, me)
	}
	if api.canSignIn("anna@example.com", oldPassword) || !api.canSignIn("anna@example.com", newPassword) {
		t.Error("only the new password should work")
	}
	status, body = api.reset("anna@example.com", code, "another-password")
	expectRefused(t, "used code", status, body)
}

func TestForgotPasswordAnswersTheSameForUnknownEmails(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	api.register("anna@example.com")

	knownStatus, known := api.auth("forgot-password", fiber.Map{"email": "anna@example.com"})
	eventually(t, "the code is emailed", func() bool { return mail.count() == 1 })
	unknownStatus, unknown := api.auth("forgot-password", fiber.Map{"email": "nobody@example.com"})
	if knownStatus != http.StatusOK || unknownStatus != knownStatus || known["message"] == nil || known["message"] != unknown["message"] {
		t.Errorf("answers differ: %d %v and %d %v", knownStatus, known, unknownStatus, unknown)
	}
	time.Sleep(100 * time.Millisecond)
	if mail.count() != 1 {
		t.Error("an unknown address got an email")
	}
	status, body := api.reset("nobody@example.com", "123456", newPassword)
	expectRefused(t, "unknown email", status, body)

	if status, _ := api.auth("forgot-password", fiber.Map{"email": " "}); status != http.StatusBadRequest {
		t.Errorf("empty email: %d", status)
	}
}

func TestAFailedEmailGivesTheSameAnswer(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	mail.down = true
	api.register("anna@example.com")
	if status, _ := api.auth("forgot-password", fiber.Map{"email": "anna@example.com"}); status != http.StatusOK {
		t.Errorf("status = %d", status)
	}
	eventually(t, "the email is tried", func() bool { return mail.failed() == 1 })
}

func TestACodeExpires(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	user := api.register("anna@example.com")
	code := api.askCode(mail, "anna@example.com")
	changeReset(t, user, map[string]any{"expires_at": ago(time.Second)})
	status, body := api.reset("anna@example.com", code, newPassword)
	expectRefused(t, "expired code", status, body)
}

func TestACodeAllowsFiveTries(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	user := api.register("anna@example.com")
	code := api.askCode(mail, "anna@example.com")

	// A password that can't be used is not a try.
	for password, want := range map[string]string{
		"short":                 "Password must be at least 8 characters",
		strings.Repeat("a", 73): "Password is too long",
	} {
		if status, body := api.reset("anna@example.com", code, password); status != http.StatusBadRequest || body["error"] != want {
			t.Errorf("password %q: %d %v", password, status, body)
		}
	}
	for range 5 {
		status, body := api.reset("anna@example.com", wrongCode(code), newPassword)
		expectRefused(t, "wrong code", status, body)
	}
	status, body := api.reset("anna@example.com", code, newPassword)
	expectRefused(t, "sixth try", status, body)
	if !api.canSignIn("anna@example.com", oldPassword) {
		t.Error("the old password stopped working")
	}

	// A new code gives new tries, and the fifth one still counts.
	changeReset(t, user, map[string]any{"sent_at": ago(2 * time.Minute)})
	code = api.askCode(mail, "anna@example.com")
	for range 4 {
		api.reset("anna@example.com", wrongCode(code), newPassword)
	}
	if status, body := api.reset("anna@example.com", code, newPassword); status != http.StatusOK {
		t.Errorf("fifth try: %d %v", status, body)
	}
}

func TestManyTriesAtOnceCannotPassTheLimit(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	user := api.register("anna@example.com")
	code := api.askCode(mail, "anna@example.com")
	atOnce(20, func() { api.reset("anna@example.com", wrongCode(code), newPassword) })
	var reset models.PasswordReset
	if err := database.DB.First(&reset, "user_id = ?", user.id).Error; err != nil || reset.Tries != 5 {
		t.Errorf("tries = %d (%v), want 5", reset.Tries, err)
	}
}

func TestACodeWorksOnceEvenWhenUsedTwiceAtOnce(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	api.register("anna@example.com")
	code := api.askCode(mail, "anna@example.com")
	var mu sync.Mutex
	worked := 0
	atOnce(4, func() {
		if status, _ := api.reset("anna@example.com", code, newPassword); status == http.StatusOK {
			mu.Lock()
			worked++
			mu.Unlock()
		}
	})
	if worked != 1 {
		t.Errorf("the code worked %d times", worked)
	}
}

func atOnce(n int, work func()) {
	var group sync.WaitGroup
	for range n {
		group.Add(1)
		go func() { defer group.Done(); work() }()
	}
	group.Wait()
}

func TestCodesAreLimitedPerAccount(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	user := api.register("anna@example.com")
	first := api.askCode(mail, "anna@example.com")

	expectNoEmail := func(why string) {
		t.Helper()
		before := mail.count()
		if status, _ := api.auth("forgot-password", fiber.Map{"email": "anna@example.com"}); status != http.StatusOK {
			t.Errorf("%s: status = %d", why, status)
		}
		time.Sleep(100 * time.Millisecond)
		if mail.count() != before {
			t.Errorf("%s: an email was sent", why)
		}
	}
	expectNoEmail("second within a minute")

	latest := first
	for range 4 {
		changeReset(t, user, map[string]any{"sent_at": ago(2 * time.Minute)})
		latest = api.askCode(mail, "anna@example.com")
	}
	changeReset(t, user, map[string]any{"sent_at": ago(2 * time.Minute)})
	expectNoEmail("sixth in a day")

	if first != latest {
		status, body := api.reset("anna@example.com", first, newPassword)
		expectRefused(t, "replaced code", status, body)
	}
	changeReset(t, user, map[string]any{"day_start": ago(25 * time.Hour)})
	if code := api.askCode(mail, "anna@example.com"); code == "" {
		t.Error("no code the next day")
	}
}

func TestTheCodeIsNotStoredReadably(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	user := api.register("anna@example.com")
	code := api.askCode(mail, "anna@example.com")
	var reset models.PasswordReset
	if err := database.DB.First(&reset, "user_id = ?", user.id).Error; err != nil {
		t.Fatal(err)
	}
	if reset.CodeHash == "" || strings.Contains(reset.CodeHash, code) {
		t.Errorf("code hash = %q", reset.CodeHash)
	}
}

func TestSomeoneWithoutAPasswordCanSetOne(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	create(t, &models.User{Email: "google@example.com", AuthProvider: "google"})
	code := api.askCode(mail, "google@example.com")
	if status, body := api.reset("google@example.com", code, newPassword); status != http.StatusOK {
		t.Fatalf("reset: %d %v", status, body)
	}
	if !api.canSignIn("google@example.com", newPassword) {
		t.Error("the new password doesn't work")
	}
}

func TestAResetSignsOutOtherSessions(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	user, friend := api.register("anna@example.com"), api.user("friend")
	boardID := api.board(user, "shared")
	database.DB.Model(&models.User{}).Where("id = ?", user.id).Update("fcm_token", "old-phone")
	addr := api.listen()
	conn, _, err := dial(addr, boardID, user)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	time.Sleep(100 * time.Millisecond)

	code := api.askCode(mail, "anna@example.com")
	status, body := api.reset("anna@example.com", code, newPassword)
	if status != http.StatusOK {
		t.Fatalf("reset: %d %v", status, body)
	}

	if status, _ := api.do(user, "GET", "/api/me", nil); status != http.StatusUnauthorized {
		t.Errorf("old session: %d, want 401", status)
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	_, _, err = conn.ReadMessage()
	if timeout, ok := err.(net.Error); err == nil || (ok && timeout.Timeout()) {
		t.Errorf("the old live connection stayed open: %v", err)
	}
	if old, status, err := dial(addr, boardID, user); err == nil {
		old.Close()
		t.Error("an old session opened a live connection")
	} else if status != http.StatusUnauthorized {
		t.Errorf("old session's live connection: %d, want 401", status)
	}
	fresh, _, err := dial(addr, boardID, testUser{token: body["token"].(string)})
	if err != nil {
		t.Errorf("new session's live connection: %v", err)
	} else {
		fresh.Close()
	}
	var after models.User
	database.DB.First(&after, "id = ?", user.id)
	if after.FCMToken != "" {
		t.Error("the old phone still gets pushes")
	}
	if status, _ := api.do(friend, "GET", "/api/me", nil); status != http.StatusOK {
		t.Errorf("someone else was signed out: %d", status)
	}
}

func TestSessionsFromBeforeThisVersionKeepWorking(t *testing.T) {
	api := newTestAPI(t)
	user := api.user("anna")
	old, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"userId": user.id.String(), "email": "anna@example.com", "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString([]byte("test-only-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if status, body := api.do(testUser{token: old}, "GET", "/api/me", nil); status != http.StatusOK {
		t.Errorf("old-style session: %d %v", status, body)
	}
}

func TestDeletingAnAccountRemovesItsReset(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	useFakeFiles(t)
	user := api.register("anna@example.com")
	api.askCode(mail, "anna@example.com")
	if status, _ := api.do(user, "DELETE", "/api/me", nil); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	if n := rows(t, &models.PasswordReset{}, "user_id = ?", user.id); n != 0 {
		t.Errorf("%d reset rows left", n)
	}
}

func TestCapitalsInAnEmailDoNotMatter(t *testing.T) {
	api, mail := newTestAPI(t), useFakeMail(t)
	// As the old app saved it.
	user := api.register("anna@example.com")
	database.DB.Model(&models.User{}).Where("id = ?", user.id).Update("email", "Anna@Example.com")

	for _, email := range []string{"anna@example.com", "Anna@Example.com", " ANNA@example.com "} {
		if !api.canSignIn(email, oldPassword) {
			t.Errorf("can't sign in as %q", email)
		}
	}
	if status, _ := api.auth("register", fiber.Map{"email": "anna@example.com", "password": oldPassword}); status != http.StatusConflict {
		t.Errorf("a second account: %d, want 409", status)
	}
	if status, body := api.reset("anna@example.com", api.askCode(mail, "anna@example.com"), newPassword); status != http.StatusOK {
		t.Errorf("reset: %d %v", status, body)
	}
	api.register("Ben@Example.com")
	if n := rows(t, &models.User{}, "email = ?", "ben@example.com"); n != 1 {
		t.Error("a new email should be saved in small letters")
	}
}

func TestAccountsThatDifferOnlyInCapitalsStayApart(t *testing.T) {
	api := newTestAPI(t)
	first := api.register("anna@example.com")
	database.DB.Model(&models.User{}).Where("id = ?", first.id).Update("email", "Anna@example.com")
	create(t, &models.User{Email: "anna@example.com"}) // no password
	if !api.canSignIn("Anna@example.com", oldPassword) {
		t.Error("the exact spelling should win")
	}
}

func TestAppleSignInFindsAnEmailWithCapitals(t *testing.T) {
	api := newTestAPI(t)
	user := api.user("someone")
	database.DB.Model(&models.User{}).Where("id = ?", user.id).Update("email", "Someone@Example.com")
	stubAppleKeyServer(t)
	_, body := api.appleLogin(fiber.Map{"identityToken": validAppleToken(t, "apple-1", "someone@example.com").sign(t)})
	if id := userIn(t, body)["id"]; id != user.id.String() {
		t.Errorf("signed in as %v, want %s", id, user.id)
	}
}

// Saving a profile or gems must not bring back what a reset just changed.
func TestOtherSavesKeepANewPassword(t *testing.T) {
	for name, save := range map[string]func(*testAPI, testUser, string) int{
		"profile": func(a *testAPI, u testUser, _ string) int {
			status, _ := a.do(u, "PUT", "/api/me", fiber.Map{"bio": "Hello"})
			return status
		},
		"gems": func(a *testAPI, u testUser, boardID string) int {
			status, _ := a.toggle(u, boardID, 0)
			return status
		},
	} {
		t.Run(name, func(t *testing.T) {
			api := newTestAPI(t)
			user := api.register("anna@example.com")
			boardID := api.board(user, "personal")
			api.goal(user, boardID, 0, "Run")

			var once sync.Once
			err := database.DB.Callback().Update().Before("gorm:begin_transaction").Register("test:reset", func(tx *gorm.DB) {
				if _, isMap := tx.Statement.Dest.(map[string]any); isMap {
					return
				}
				if err := tx.Statement.Parse(tx.Statement.Model); err != nil || tx.Statement.Schema.Table != "users" {
					return
				}
				once.Do(func() {
					database.DB.Exec("UPDATE users SET password = 'new', session_version = 1 WHERE id = ?", user.id)
				})
			})
			if err != nil {
				t.Fatal(err)
			}
			if status := save(api, user, boardID); status != http.StatusOK {
				t.Fatalf("save: %d", status)
			}
			var after models.User
			database.DB.First(&after, "id = ?", user.id)
			if after.Password != "new" || after.SessionVersion != 1 {
				t.Error("the save brought back the old password or sessions")
			}
			if name == "profile" && after.Bio != "Hello" {
				t.Error("the profile wasn't saved")
			}
			if name == "gems" && (after.TotalGems == 0 || after.DailyStreak != 1 || after.LastActiveDate == nil) {
				t.Errorf("gems = %d, streak = %d", after.TotalGems, after.DailyStreak)
			}
		})
	}
}
