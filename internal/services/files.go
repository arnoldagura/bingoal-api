package services

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/arnold/bingoals-api/internal/config"
	"github.com/arnold/bingoals-api/internal/database"
	"github.com/arnold/bingoals-api/internal/models"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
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

// DeleteUnwantedFiles deletes photos of deleted accounts. One that can't be
// deleted now stays on the list for the next run (at start-up, or when
// someone else deletes their account).
func DeleteUnwantedFiles() {
	var unwanted []models.Upload
	if err := database.DB.Where("unwanted = ?", true).Find(&unwanted).Error; err != nil {
		log.Printf("Reading unwanted photos failed: %v", err)
		return
	}
	for _, upload := range unwanted {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := Files.Delete(ctx, upload.URL)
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
