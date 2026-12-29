package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// cleanEmail is how emails are saved: without spaces and in small letters.
func cleanEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// findUserByEmail ignores capitals, because older accounts were saved as typed.
// If two accounts differ only in capitals, the exact spelling wins.
func findUserByEmail(email string) (models.User, error) {
	var user models.User
	typed := strings.TrimSpace(email)
	err := database.DB.Where("email = ? OR LOWER(email) = ?", typed, cleanEmail(email)).
		Order(clause.Expr{SQL: "CASE WHEN email = ? THEN 0 ELSE 1 END, created_at", Vars: []any{typed}}).
		Take(&user).Error
	return user, err
}

// passwordProblem says why a new password can't be used, or is empty.
func passwordProblem(password string) string {
	switch {
	case len(password) < 8:
		return "Password must be at least 8 characters"
	case len(password) > 72: // bcrypt can't take more
		return "Password is too long"
	}
	return ""
}

func Register(c *fiber.Ctx) error {
	var req models.RegisterRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	if req.Email == "" || req.Password == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Email and password are required",
		})
	}

	if problem := passwordProblem(req.Password); problem != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": problem,
		})
	}
	if err := checkWords(&req.Name); err != nil {
		return err
	}

	// Check if user exists
	if _, err := findUserByEmail(req.Email); err == nil {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"error": "Email already registered",
		})
	}

	// Hash password
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to hash password",
		})
	}

	// Create user
	user := models.User{
		Email:    cleanEmail(req.Email),
		Password: string(hashedPassword),
		Name:     req.Name,
	}

	if err := database.DB.Create(&user).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to create user",
		})
	}

	// Generate token
	token, err := middleware.GenerateToken(user)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to generate token",
		})
	}

	return c.Status(fiber.StatusCreated).JSON(models.AuthResponse{
		Token: token,
		User:  user,
	})
}

func Login(c *fiber.Ctx) error {
	log.Println("--- Inside Login Handler ---") // Basic log
	var req models.LoginRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	if req.Email == "" || req.Password == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Email and password are required",
		})
	}

	// Find user
	user, err := findUserByEmail(req.Email)
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Invalid credentials",
		})
	}

	// Check password
	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(req.Password)); err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Invalid credentials",
		})
	}

	// Generate token
	token, err := middleware.GenerateToken(user)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to generate token",
		})
	}

	return c.JSON(models.AuthResponse{
		Token: token,
		User:  user,
	})
}

func GetMe(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)

	var user models.User
	if err := database.DB.First(&user, userID).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "User not found",
		})
	}

	return c.JSON(fiber.Map{
		"id":             user.ID,
		"email":          user.Email,
		"authProvider":   user.AuthProvider,
		"appleLinked":    user.AppleSub != nil,
		"name":           user.Name,
		"displayName":    user.DisplayName,
		"avatarUrl":      user.AvatarURL,
		"bio":            user.Bio,
		"dailyStreak":    user.DailyStreak,
		"totalGems":      user.TotalGems,
		"lastActiveDate": user.LastActiveDate,
		"level":          user.Level(),
		"createdAt":      user.CreatedAt,
		"updatedAt":      user.UpdatedAt,
	})
}

func UpdateProfile(c *fiber.Ctx) error {
	userID := middleware.GetUserID(c)

	var user models.User
	if err := database.DB.First(&user, userID).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "User not found",
		})
	}

	var req models.UpdateProfileRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}
	if err := checkWords(req.DisplayName, req.Name, req.Bio); err != nil {
		return err
	}
	if err := checkPhoto(req.AvatarURL, &user.AvatarURL); err != nil {
		return err
	}

	if req.DisplayName != nil && len(*req.DisplayName) <= 100 {
		user.DisplayName = *req.DisplayName
	}
	oldPhoto := user.AvatarURL
	if req.AvatarURL != nil && len(*req.AvatarURL) <= 500 {
		user.AvatarURL = *req.AvatarURL
	}
	if req.Bio != nil && len(*req.Bio) <= 500 {
		user.Bio = *req.Bio
	}
	if req.Name != nil && len(*req.Name) <= 100 {
		user.Name = *req.Name
	}

	// Only these fields: writing the whole account could undo a password reset
	if err := database.DB.Model(&user).Select("DisplayName", "AvatarURL", "Bio", "Name").Updates(&user).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to update profile",
		})
	}
	if user.AvatarURL != oldPhoto {
		deletePhotos(oldPhoto)
	}

	return c.JSON(fiber.Map{
		"id":             user.ID,
		"email":          user.Email,
		"authProvider":   user.AuthProvider,
		"appleLinked":    user.AppleSub != nil,
		"name":           user.Name,
		"displayName":    user.DisplayName,
		"avatarUrl":      user.AvatarURL,
		"bio":            user.Bio,
		"dailyStreak":    user.DailyStreak,
		"totalGems":      user.TotalGems,
		"lastActiveDate": user.LastActiveDate,
		"level":          user.Level(),
		"createdAt":      user.CreatedAt,
		"updatedAt":      user.UpdatedAt,
	})
}

func GetUserProfile(c *fiber.Ctx) error {
	requesterID := middleware.GetUserID(c)
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid user ID",
		})
	}

	// Users can view their own profile, or profiles of users they share a board with
	if id != requesterID {
		var sharedCount int64
		database.DB.Raw(`
			SELECT COUNT(*) FROM board_members bm1
			JOIN board_members bm2 ON bm1.board_id = bm2.board_id
			WHERE bm1.user_id = ? AND bm2.user_id = ?
		`, requesterID, id).Scan(&sharedCount)
		if sharedCount == 0 {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
				"error": "User not found",
			})
		}
	}

	var user models.User
	if err := database.DB.First(&user, id).Error; err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "User not found",
		})
	}

	// Return limited public profile (no email, no streak internals)
	return c.JSON(fiber.Map{
		"id":          user.ID,
		"name":        user.Name,
		"displayName": user.DisplayName,
		"avatarUrl":   user.AvatarURL,
		"bio":         user.Bio,
		"level":       user.Level(),
	})
}

// googleTokenInfo represents the response from Google's tokeninfo endpoint
type googleTokenInfo struct {
	Aud           string `json:"aud"`
	Email         string `json:"email"`
	EmailVerified string `json:"email_verified"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
	Sub           string `json:"sub"`
}

func GoogleLogin(c *fiber.Ctx) error {
	var req models.GoogleAuthRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	if req.IDToken == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "ID token is required",
		})
	}

	// Verify the Google ID token
	tokenInfo, err := verifyGoogleIDToken(req.IDToken)
	if err != nil {
		log.Printf("Google token verification failed: %v", err)
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Invalid Google token",
		})
	}

	// Verify the audience matches one of our client IDs (comma-separated).
	// The token's aud will be the iOS client ID when signing in from iOS,
	// or the web client ID from other platforms.
	allowedIDs := os.Getenv("GOOGLE_CLIENT_IDS")
	if allowedIDs != "" {
		valid := false
		for _, id := range strings.Split(allowedIDs, ",") {
			if strings.TrimSpace(id) == tokenInfo.Aud {
				valid = true
				break
			}
		}
		if !valid {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Token not intended for this app",
			})
		}
	}

	if tokenInfo.Email == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Email not available from Google account",
		})
	}

	// Find or create user by email
	user, err := findUserByEmail(tokenInfo.Email)
	if err != nil {
		// User doesn't exist — create new account
		user = models.User{
			Email:        cleanEmail(tokenInfo.Email),
			Name:         tokenInfo.Name,
			AuthProvider: "google",
		}
		if err := database.DB.Create(&user).Error; err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to create user",
			})
		}
	}

	// Generate JWT
	token, err := middleware.GenerateToken(user)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to generate token",
		})
	}

	return c.JSON(models.AuthResponse{
		Token: token,
		User:  user,
	})
}

// AppleLogin signs a user in with an Apple identity token from the iOS app.
// It finds the user by Apple id, then by email (linking the account), and
// otherwise creates one. The response matches GoogleLogin's.
func AppleLogin(c *fiber.Ctx) error {
	var req models.AppleAuthRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request body",
		})
	}

	if req.IdentityToken == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Identity token is required",
		})
	}

	claims, err := verifyAppleIdentityToken(req.IdentityToken)
	if err != nil {
		log.Printf("Apple token verification failed: %v", err)
		if errors.Is(err, errAppleKeysUnavailable) {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
				"error": "Could not reach Apple, please try again",
			})
		}
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Invalid Apple token",
		})
	}

	user, err := findOrCreateAppleUser(claims, req.Name)
	switch {
	case errors.Is(err, errAppleNoEmail):
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Email not available from Apple account",
		})
	case errors.Is(err, errAppleLinkedElsewhere):
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"error": "This email is already linked to a different Apple ID",
		})
	case err != nil:
		log.Printf("Apple sign-in user lookup failed: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to sign in with Apple",
		})
	}

	token, err := middleware.GenerateToken(user)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to generate token",
		})
	}

	return c.JSON(models.AuthResponse{
		Token: token,
		User:  user,
	})
}

var (
	errAppleNoEmail         = errors.New("apple token has no verified email")
	errAppleLinkedElsewhere = errors.New("email is linked to another Apple ID")
)

// findOrCreateAppleUser looks the user up by Apple id, then by email, and
// creates a new "apple" user when neither matches.
func findOrCreateAppleUser(claims *appleClaims, name string) (models.User, error) {
	var user models.User
	err := database.DB.Where("apple_sub = ?", claims.Subject).First(&user).Error
	if err == nil || !errors.Is(err, gorm.ErrRecordNotFound) {
		return user, err
	}

	email := claims.verifiedEmail()
	if email == "" {
		return models.User{}, errAppleNoEmail
	}

	user, err = findUserByEmail(email)
	if err == nil {
		return linkAppleID(user, claims.Subject)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return models.User{}, err
	}

	sub := claims.Subject
	user = models.User{
		Email:        cleanEmail(email),
		Name:         appleUserName(name, email),
		AuthProvider: "apple",
		AppleSub:     &sub,
	}
	return user, database.DB.Create(&user).Error
}

// linkAppleID records the Apple id on an account first made another way.
func linkAppleID(user models.User, sub string) (models.User, error) {
	if user.AppleSub != nil {
		return models.User{}, errAppleLinkedElsewhere
	}
	if err := database.DB.Model(&user).Update("apple_sub", sub).Error; err != nil {
		return models.User{}, err
	}
	return user, nil
}

// appleUserName uses the name the app sent, or the part of the email before "@".
func appleUserName(name, email string) string {
	if name = strings.TrimSpace(name); name != "" && utf8.RuneCountInString(name) <= 100 {
		return name
	}
	local, _, _ := strings.Cut(email, "@")
	return local
}

// verifyGoogleIDToken verifies a Google ID token using Google's tokeninfo endpoint
func verifyGoogleIDToken(idToken string) (*googleTokenInfo, error) {
	resp, err := http.Get("https://oauth2.googleapis.com/tokeninfo?id_token=" + idToken)
	if err != nil {
		return nil, fmt.Errorf("failed to verify token: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token verification failed with status %d", resp.StatusCode)
	}

	var info googleTokenInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, fmt.Errorf("failed to decode token info: %w", err)
	}

	return &info, nil
}
