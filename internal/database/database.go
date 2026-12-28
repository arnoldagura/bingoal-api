package database

import (
	"log"
	"os"
	"strings"
	"time"

	"github.com/arnold/bingoals-api/internal/config"
	"github.com/arnold/bingoals-api/internal/models"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var DB *gorm.DB

func Connect(cfg *config.Config) error {
	var dialector gorm.Dialector

	// Use PostgreSQL if URL starts with postgres, otherwise SQLite
	if strings.HasPrefix(cfg.DatabaseURL, "postgres") {
		dialector = postgres.Open(cfg.DatabaseURL)
	} else {
		dialector = sqlite.Open(cfg.DatabaseURL)
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger: logger.New(log.New(os.Stdout, "", log.LstdFlags), logger.Config{
			SlowThreshold:             200 * time.Millisecond,
			LogLevel:                  logger.Warn,
			IgnoreRecordNotFoundError: true,
			ParameterizedQueries:      true, // keep users' goals out of the logs
		}),
	})
	if err != nil {
		return err
	}

	DB = db
	return nil
}

func Migrate() error {
	needsRewardBackfill := DB.Migrator().HasTable(&models.Goal{}) &&
		!DB.Migrator().HasColumn(&models.Goal{}, "RewardedAt")

	if err := DB.AutoMigrate(
		&models.User{},
		&models.Board{},
		&models.Goal{},
		&models.MiniGoal{},
		&models.Reflection{},
		&models.BoardMember{},
		&models.BoardInvite{},
		&models.Activity{},
		&models.Reaction{},
		&models.Comment{},
		&models.Notification{},
		&models.GoalMember{},
		&models.MiniGoalMember{},
		&models.GoalMemory{},
		&models.SharedReflection{},
		&models.Vote{},
		&models.Upload{},
		&models.Report{},
		&models.Block{},
		&models.PasswordReset{},
	); err != nil {
		return err
	}

	if needsRewardBackfill {
		return backfillRewards()
	}
	return nil
}

// backfillRewards marks goals completed before rewards were tracked as paid.
func backfillRewards() error {
	for _, model := range []any{&models.Goal{}, &models.GoalMember{}} {
		if err := DB.Model(model).
			Where("completed_at IS NOT NULL").
			UpdateColumn("rewarded_at", gorm.Expr("completed_at")).Error; err != nil {
			return err
		}
	}
	return nil
}
