package persistent

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"main/internal/entity"
	"strconv"
	"strings"
	"time"
)

// Kind=password records a reviewed numeric legacy login without linking Telegram.
type AuthMapping struct {
	UserID     uuid.UUID `json:"userId"`
	Kind       string    `json:"kind"`
	TelegramID string    `json:"telegramId"`
	Evidence   string    `json:"evidence"`
}

func ValidateAuthMappings(ctx context.Context, db *gorm.DB, mappings []AuthMapping, apply bool) error {
	if len(mappings) == 0 {
		return errors.New("mapping list is empty")
	}
	users := map[uuid.UUID]bool{}
	subjects := map[string]bool{}
	for i := range mappings {
		m := &mappings[i]
		if m.Kind == "" {
			m.Kind = "telegram"
		}
		if m.UserID == uuid.Nil || len(strings.TrimSpace(m.Evidence)) < 20 || users[m.UserID] {
			return errors.New("invalid, duplicate, or undocumented identity")
		}
		users[m.UserID] = true
		if m.Kind == "telegram" {
			n, err := strconv.ParseInt(m.TelegramID, 10, 64)
			if err != nil || n <= 0 || strconv.FormatInt(n, 10) != m.TelegramID || subjects[m.TelegramID] {
				return errors.New("invalid telegram identity")
			}
			subjects[m.TelegramID] = true
		} else if m.Kind != "password" || m.TelegramID != "" {
			return errors.New("invalid migration kind")
		}
	}
	db = db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if apply {
			if err := MigrateAuth(tx); err != nil {
				return errors.New("cannot provision auth schema")
			}
		}
		hasIdentity := tx.Migrator().HasTable(&entity.AuthIdentity{})
		hasDecision := tx.Migrator().HasTable(&entity.AuthMigrationDecision{})
		for _, m := range mappings {
			var u UserModel
			if err := tx.First(&u, "id = ?", m.UserID).Error; err != nil {
				return errors.New("unknown account")
			}
			if m.Kind == "password" {
				if _, err := bcrypt.Cost([]byte(u.Password)); err != nil {
					return errors.New("password-only decision requires a working password hash")
				}
			}
			if hasDecision {
				var existing entity.AuthMigrationDecision
				err := tx.First(&existing, "user_id = ?", m.UserID).Error
				if err == nil {
					if existing.Kind != m.Kind || existing.Subject != m.TelegramID {
						return errors.New("immutable migration decision conflicts")
					}
					// The decision and its first application are committed together.
					// Current identities may have changed since that migration.
					continue
				} else if !errors.Is(err, gorm.ErrRecordNotFound) {
					return errors.New("cannot read migration decision")
				} else if apply {
					if err = tx.Create(&entity.AuthMigrationDecision{UserID: m.UserID, Kind: m.Kind, Subject: m.TelegramID, Evidence: m.Evidence, ReviewedAt: time.Now()}).Error; err != nil {
						return errors.New("cannot record migration decision")
					}
				}
			}
			if m.Kind == "password" {
				continue
			}
			if hasIdentity {
				var existing entity.AuthIdentity
				err := tx.Where("subject = ? OR user_id = ?", m.TelegramID, m.UserID).First(&existing).Error
				if err == nil {
					if existing.UserID != m.UserID || existing.Subject != m.TelegramID {
						return errors.New("identity conflict")
					}
				} else if !errors.Is(err, gorm.ErrRecordNotFound) {
					return errors.New("cannot validate identity")
				} else if apply {
					if err = tx.Create(&entity.AuthIdentity{UserID: m.UserID, Subject: m.TelegramID}).Error; err != nil {
						return errors.New("cannot apply identity")
					}
				}
			}
			if apply && u.Password == m.TelegramID {
				if err := tx.Model(&UserModel{}).Where("id = ?", u.ID).Update("password", "").Error; err != nil {
					return errors.New("cannot clear historical non-password")
				}
			}
		}
		return nil
	})
}
