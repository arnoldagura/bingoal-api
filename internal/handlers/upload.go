package handlers

import (
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/arnold/bingoals-api/internal/services"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

func UploadImage(c *fiber.Ctx) error {
	file, err := c.FormFile("image")
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "No image file provided",
		})
	}

	// Validate file type
	ext := strings.ToLower(filepath.Ext(file.Filename))
	allowed := map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".webp": true}
	if !allowed[ext] {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Only jpg, png, and webp images are allowed",
		})
	}

	// Limit to 5MB
	if file.Size > 5*1024*1024 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Image must be under 5MB",
		})
	}

	// Read file bytes
	src, err := file.Open()
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to open image",
		})
	}
	defer src.Close()

	data, err := io.ReadAll(src)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to read image",
		})
	}

	// Validate file content by checking magic bytes (MIME sniffing)
	detectedType := http.DetectContentType(data)
	allowedMIME := map[string]bool{
		"image/jpeg": true,
		"image/png":  true,
		"image/webp": true,
	}
	if !allowedMIME[detectedType] {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "File content does not match an allowed image type",
		})
	}

	name := uuid.New().String() + ext
	imageURL, err := services.Files.Put(c.Context(), name, detectedType, data)
	if err != nil {
		log.Printf("Uploading a photo failed: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to upload image",
		})
	}
	// Without this the photo would outlive a deleted account
	if err := database.DB.Create(&models.Upload{URL: imageURL, UserID: middleware.GetUserID(c)}).Error; err != nil {
		log.Printf("Recording a photo failed: %v", err)
		if err := services.Files.Delete(c.Context(), imageURL); err != nil {
			log.Printf("Deleting an unrecorded photo failed: %v", err)
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to upload image",
		})
	}
	return c.JSON(fiber.Map{
		"url": imageURL,
	})
}
