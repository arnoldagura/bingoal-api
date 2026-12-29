package services

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"path"
	"strings"
	"time"

	"github.com/arnold/bingoals-api/internal/config"
	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
)

// FileStore keeps the photos people send.
type FileStore interface {
	// Put saves a file and returns its public address.
	Put(ctx context.Context, name, contentType string, data []byte) (string, error)
	Delete(ctx context.Context, url string) error
	// Owns tells whether the address points into this store.
	Owns(url string) bool
}

// Files is where photos go. Tests replace it.
var Files FileStore = r2Files{}

// r2Files keeps photos in Cloudflare R2.
type r2Files struct{}

func (r2Files) client(cfg *config.Config) *s3.Client {
	return s3.NewFromConfig(aws.Config{
		Region:       "auto",
		Credentials:  credentials.NewStaticCredentialsProvider(cfg.R2AccessKeyID, cfg.R2SecretKey, ""),
		BaseEndpoint: aws.String(fmt.Sprintf("https://%s.r2.cloudflarestorage.com", cfg.R2AccountID)),
	})
}

func r2Address(cfg *config.Config) string { return strings.TrimRight(cfg.R2PublicURL, "/") + "/" }

func (f r2Files) Put(ctx context.Context, name, contentType string, data []byte) (string, error) {
	cfg := config.Load()
	_, err := f.client(cfg).PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(cfg.R2Bucket),
		Key:         aws.String(name),
		Body:        bytes.NewReader(data),
		ContentType: aws.String(contentType),
	})
	return r2Address(cfg) + name, err
}

func (f r2Files) Delete(ctx context.Context, url string) error {
	cfg := config.Load()
	_, err := f.client(cfg).DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(cfg.R2Bucket),
		Key:    aws.String(strings.TrimPrefix(url, r2Address(cfg))),
	})
	return err
}

func (f r2Files) Owns(url string) bool {
	cfg := config.Load()
	return cfg.R2PublicURL != "" && strings.HasPrefix(url, r2Address(cfg))
}

// SavePhoto stores a photo, and its small copy if there is one, and returns the
// photo's address. After an error, DeletePhoto removes what was already stored.
func SavePhoto(ctx context.Context, photo, small []byte, contentType, ext string) (string, error) {
	name := uuid.NewString() + ext
	if small == nil {
		return Files.Put(ctx, name, contentType, photo)
	}
	name = strings.TrimSuffix(name, ext) + "-large" + ext
	url, err := Files.Put(ctx, name, contentType, photo)
	if err == nil {
		_, err = Files.Put(ctx, smallCopy(name), contentType, small)
	}
	return url, err
}

// DeletePhoto removes a photo and its small copy from storage.
func DeletePhoto(ctx context.Context, url string) error {
	if small := smallCopy(url); small != "" {
		if err := Files.Delete(ctx, small); err != nil {
			return err
		}
	}
	return Files.Delete(ctx, url)
}

// smallCopy is the address of a photo's small copy, or "" when it has none:
// …-large.avif becomes …-small.avif. The iPhone app does the same.
func smallCopy(url string) string {
	ext := path.Ext(url)
	name, found := strings.CutSuffix(url, "-large"+ext)
	if !found {
		return ""
	}
	return name + "-small" + ext
}

// IsSmallCopy tells whether the address is that of a small copy. Those are
// never listed anywhere, and only deleted together with their photo.
func IsSmallCopy(url string) bool {
	return strings.HasSuffix(url, "-small"+path.Ext(url))
}

// DeleteUnwantedFiles deletes photos that were removed, or whose account was.
// One that can't be deleted now stays on the list for the next run (at
// start-up, or when someone else removes a photo or their account).
func DeleteUnwantedFiles() {
	var unwanted []models.Upload
	if err := database.DB.Where("unwanted = ?", true).Find(&unwanted).Error; err != nil {
		log.Printf("Reading unwanted photos failed: %v", err)
		return
	}
	for _, upload := range unwanted {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := DeletePhoto(ctx, upload.URL)
		cancel()
		if err != nil {
			log.Printf("Deleting a photo failed, will try again later: %v", err)
			continue
		}
		if err := database.DB.Delete(&upload).Error; err != nil {
			log.Printf("Forgetting a deleted photo failed: %v", err)
		}
	}
}
