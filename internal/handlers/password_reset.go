package handlers

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math/big"
	"os"
	"strings"
	"time"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/arnold/bingoals-api/internal/services"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	resetCodeLife    = 15 * time.Minute
	resetTries       = 5
	resetEmailGap    = time.Minute
	resetEmailsDaily = 5
)

var errWrongResetCode = errors.New("wrong or expired reset code")

// ForgotPassword emails a code to choose a new password with. The answer and
// its speed are the same whether or not the email has an account.
func ForgotPassword(c *fiber.Ctx) error {
	var req models.ForgotPasswordRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}
	if strings.TrimSpace(req.Email) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Email is required"})
	}
	email := strings.Clone(req.Email) // Fiber reuses the request's memory after the answer
	go func() {
		if err := sendResetCode(email); err != nil {
			log.Printf("Sending a password code failed: %v", err)
		}
	}()
	return c.JSON(fiber.Map{"message": "If there's an account for this email, we've sent a code."})
}

func sendResetCode(email string) error {
	user, err := findUserByEmail(email)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return err
	}
	code := fmt.Sprintf("%06d", n)
	allowed, err := saveResetCode(user.ID, code)
	if err != nil || !allowed {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return services.Mail.Send(ctx, user.Email, "Your Bingoals password code", fmt.Sprintf(`Your code is %s

Enter it in Bingoals to choose a new password. It works once, for %d minutes.

If you didn't ask for this, you can ignore this email. Your password stays the same.
`, code, int(resetCodeLife.Minutes())))
}

// saveResetCode replaces the account's code, and is false when it already got
// one in the last minute or five in a day. One UPDATE checks and counts, so
// requests at the same moment can't pass the limit.
func saveResetCode(userID uuid.UUID, code string) (bool, error) {
	now := time.Now().UTC()
	dayAgo := now.Add(-24 * time.Hour)
	if err := database.DB.Clauses(clause.OnConflict{DoNothing: true}).
		Create(&models.PasswordReset{UserID: userID}).Error; err != nil {
		return false, err
	}
	res := database.DB.Model(&models.PasswordReset{}).
		Where("user_id = ? AND sent_at <= ? AND (sent_today < ? OR day_start <= ?)",
			userID, now.Add(-resetEmailGap), resetEmailsDaily, dayAgo).
		Updates(map[string]any{
			"code_hash":  hashResetCode(userID, code),
			"expires_at": now.Add(resetCodeLife),
			"tries":      0,
			"sent_at":    now,
			"sent_today": gorm.Expr("CASE WHEN day_start <= ? THEN 1 ELSE sent_today + 1 END", dayAgo),
			"day_start":  gorm.Expr("CASE WHEN day_start <= ? THEN ? ELSE day_start END", dayAgo, now),
		})
	return res.RowsAffected == 1, res.Error
}

// hashResetCode is keyed with the server's secret: a plain hash of six digits
// is easily guessed by anyone who gets to see the database.
func hashResetCode(userID uuid.UUID, code string) string {
	mac := hmac.New(sha256.New, []byte(os.Getenv("JWT_SECRET")))
	mac.Write([]byte("password-reset:" + userID.String() + ":" + code))
	return hex.EncodeToString(mac.Sum(nil))
}

// ResetPassword sets a new password with an emailed code, signs out every old
// session and signs in here.
func ResetPassword(c *fiber.Ctx) error {
	var req models.ResetPasswordRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}
	if problem := passwordProblem(req.Password); problem != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": problem})
	}

	user, err := resetPassword(req)
	if errors.Is(err, errWrongResetCode) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "That code is wrong or has expired"})
	}
	if err != nil {
		log.Printf("Password reset failed: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to reset password"})
	}
	WS.DisconnectUser(user.ID)

	token, err := middleware.GenerateToken(user)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to generate token"})
	}
	return c.JSON(models.AuthResponse{Token: token, User: user})
}

func resetPassword(req models.ResetPasswordRequest) (models.User, error) {
	user, err := findUserByEmail(req.Email)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return models.User{}, err
	}
	// An unknown email goes on with an empty id, which matches no code.
	now := time.Now().UTC()
	try := database.DB.Model(&models.PasswordReset{}).
		Where("user_id = ? AND code_hash <> '' AND expires_at > ? AND tries < ?", user.ID, now, resetTries).
		Update("tries", gorm.Expr("tries + 1"))
	if try.Error != nil {
		return models.User{}, try.Error
	}
	if try.RowsAffected == 0 {
		return models.User{}, errWrongResetCode
	}

	err = database.DB.Transaction(func(tx *gorm.DB) error {
		// Taking the code away is what checks it, so it can't be used twice.
		used := tx.Model(&models.PasswordReset{}).
			Where("user_id = ? AND code_hash = ?", user.ID, hashResetCode(user.ID, strings.TrimSpace(req.Code))).
			Update("code_hash", "")
		if used.Error != nil {
			return used.Error
		}
		if used.RowsAffected == 0 {
			return errWrongResetCode
		}
		hashed, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		if err := tx.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
			"password":        string(hashed),
			"session_version": gorm.Expr("session_version + 1"),
			"fcm_token":       "", // the old phone gets no more pushes
		}).Error; err != nil {
			return err
		}
		return tx.First(&user, "id = ?", user.ID).Error
	})
	return user, err
}
