package handlers

import (
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/middleware"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/arnold/bingoals-api/internal/services"
	"github.com/gofiber/fiber/v2"
)

const maxPhotoBytes = 5 * 1024 * 1024

// photoTypes are the kinds of pictures people can send, and how their files end.
var photoTypes = map[string]string{
	"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "image/avif": ".avif",
}

// photoColumns is where the addresses of photos are kept.
var photoColumns = map[any]string{
	&models.GoalMemory{}: "image_url", &models.Goal{}: "image_url", &models.MiniGoal{}: "image_url", &models.User{}: "avatar_url",
}

// UploadImage saves a photo ("image"), and a small copy for lists if the app
// sends one too ("small"). The answer is the photo's address. The small copy's
// address is the same, with "-small" instead of "-large" at the end of the name.
func UploadImage(c *fiber.Ctx) error {
	photo, kind, err := readPhoto(c, "image")
	if err != nil {
		return err
	}
	if photo == nil {
		return fiber.NewError(fiber.StatusBadRequest, "No image file provided")
	}
	small, smallKind, err := readPhoto(c, "small")
	if err != nil {
		return err
	}
	if small != nil && smallKind != kind {
		return fiber.NewError(fiber.StatusBadRequest, "Both sizes must be the same type of image")
	}

	url, err := services.SavePhoto(c.Context(), photo, small, kind, photoTypes[kind])
	if err == nil {
		// Without this the photo would outlive a deleted account
		err = database.DB.Create(&models.Upload{URL: url, UserID: middleware.GetUserID(c)}).Error
	}
	if err != nil {
		log.Printf("Saving a photo failed: %v", err)
		if err := services.DeletePhoto(c.Context(), url); err != nil {
			log.Printf("Deleting a photo that wasn't saved failed: %v", err)
		}
		return fiber.NewError(fiber.StatusInternalServerError, "Failed to upload image")
	}
	return c.JSON(fiber.Map{"url": url})
}

// readPhoto returns a picture from the form and its type, or nil if it wasn't sent.
func readPhoto(c *fiber.Ctx, field string) (data []byte, kind string, err error) {
	header, missing := c.FormFile(field)
	if missing != nil {
		return nil, "", nil
	}
	if header.Size > maxPhotoBytes {
		return nil, "", fiber.NewError(fiber.StatusBadRequest, "Image must be under 5MB")
	}
	file, err := header.Open()
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	if data, err = io.ReadAll(file); err != nil {
		return nil, "", err
	}
	// The content decides, not the name. Go doesn't recognise AVIF itself.
	kind = http.DetectContentType(data)
	if len(data) >= 12 && string(data[4:12]) == "ftypavif" {
		kind = "image/avif"
	}
	if photoTypes[kind] == "" {
		return nil, "", fiber.NewError(fiber.StatusBadRequest, "Only JPEG, PNG, WebP and AVIF images are allowed")
	}
	return data, kind, nil
}

// checkPhoto refuses a photo address outside our own storage: the phones of
// everyone on a shared board load it, and would show another server their
// internet address. Empty (no photo) and the address already saved are fine.
func checkPhoto(url, saved *string) error {
	if url == nil || *url == "" || (saved != nil && *url == *saved) {
		return nil
	}
	// We never give out ?, # or %. They would load the same photo under another
	// address, and a report couldn't tell who sent it.
	if !services.Files.Owns(*url) || services.IsSmallCopy(*url) || strings.ContainsAny(*url, "?#%") {
		return fiber.NewError(fiber.StatusBadRequest, "This photo isn't from Bingoals. Please upload it first.")
	}
	return nil
}

// deletePhotos takes photos that were just removed from a goal, milestone or
// profile out of storage too, unless they are still used somewhere or somebody
// reported them. Photos it can't mark now are deleted with the account.
func deletePhotos(urls ...string) {
	if len(urls) == 0 {
		return
	}
	reported := database.DB.Model(&models.Report{}).Select("1").Where("reports.content LIKE '%' || uploads.url || '%'")
	unused := database.DB.Model(&models.Upload{}).Where("url IN ? AND NOT EXISTS (?)", urls, reported)
	for model, column := range photoColumns {
		unused = unused.Where("url NOT IN (?)", database.DB.Model(model).Select(column).Where(column+" IN ?", urls))
	}
	if err := unused.UpdateColumn("unwanted", true).Error; err != nil {
		log.Printf("Marking removed photos failed: %v", err)
		return
	}
	go services.DeleteUnwantedFiles()
}
