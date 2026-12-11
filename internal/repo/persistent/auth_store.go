package persistent

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"main/internal/entity"
	"main/internal/repo"
	"time"
)

type AuthStore struct {
	db     *gorm.DB
	locked bool
}

func NewAuthStore(db *gorm.DB) *AuthStore {
	return &AuthStore{db: db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})}
}
func MigrateAuth(db *gorm.DB) error {
	if err := db.AutoMigrate(&entity.AuthAccount{}, &entity.AuthIdentity{}, &entity.AuthSession{}, &entity.AuthAction{}, &entity.AuthMail{}, &entity.AuthMigrationDecision{}); err != nil {
		return err
	}
	if db.Migrator().HasIndex(&entity.AuthAccount{}, "idx_auth_accounts_pending_email") {
		if err := db.Migrator().DropIndex(&entity.AuthAccount{}, "idx_auth_accounts_pending_email"); err != nil {
			return err
		}
	}
	return db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_auth_registration_email ON auth_accounts (pending_email) WHERE registration_pending = true AND pending_email IS NOT NULL").Error
}
func (s *AuthStore) Transact(ctx context.Context, fn func(repo.AuthStore) error) error {
	for attempt := 0; attempt < 3; attempt++ {
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return fn(&AuthStore{db: tx, locked: true}) })
		var pg *pgconn.PgError
		if err == nil || !errors.As(err, &pg) || (pg.Code != "40P01" && pg.Code != "40001") {
			return err
		}
		if attempt == 2 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 20 * time.Millisecond):
		}
	}
	return errors.New("transaction retry exhausted")
}
func (s *AuthStore) query() *gorm.DB {
	if s.locked {
		return s.db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	return s.db
}
func authErr(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return repo.ErrDuplicate
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return repo.ErrNotFound
	}
	return err
}
func (s *AuthStore) User(id uuid.UUID) (entity.User, error) {
	var m UserModel
	err := s.query().First(&m, "id = ?", id).Error
	return toUserEntity(m), authErr(err)
}
func (s *AuthStore) LegacyUser(name string) (entity.User, error) {
	var m UserModel
	err := s.query().First(&m, "username = ?", name).Error
	return toUserEntity(m), authErr(err)
}
func (s *AuthStore) CreateUser(u entity.User) error {
	m := toUserModel(u)
	return s.db.Create(&m).Error
}
func (s *AuthStore) SetPassword(id uuid.UUID, hash string) error {
	return s.db.Model(&UserModel{}).Where("id = ?", id).Update("password", hash).Error
}
func (s *AuthStore) Account(id uuid.UUID) (entity.AuthAccount, error) {
	var a entity.AuthAccount
	err := s.query().First(&a, "user_id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// The caller must lock the user first when materializing a legacy account.
		a = entity.AuthAccount{UserID: id}
		err = s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&a).Error
		if err == nil {
			err = s.query().First(&a, "user_id = ?", id).Error
		}
	}
	return a, authErr(err)
}
func (s *AuthStore) EmailAccount(email string, pending bool) (entity.AuthAccount, error) {
	var a entity.AuthAccount
	field := "email"
	if pending {
		field = "pending_email"
	}
	q := s.query()
	if pending {
		q = q.Where("registration_pending = ?", true)
	}
	err := q.First(&a, field+" = ?", email).Error
	return a, authErr(err)
}
func (s *AuthStore) SaveAccount(a entity.AuthAccount) error { return authErr(s.db.Save(&a).Error) }
func (s *AuthStore) Identity(subject string) (entity.AuthIdentity, error) {
	var i entity.AuthIdentity
	err := s.query().First(&i, "subject = ?", subject).Error
	return i, authErr(err)
}
func (s *AuthStore) UserIdentity(user uuid.UUID) (entity.AuthIdentity, error) {
	var i entity.AuthIdentity
	err := s.query().First(&i, "user_id = ?", user).Error
	return i, authErr(err)
}
func (s *AuthStore) PutIdentity(i entity.AuthIdentity) error { return authErr(s.db.Create(&i).Error) }
func (s *AuthStore) RemoveIdentity(id uuid.UUID) error {
	return s.db.Where("user_id = ?", id).Delete(&entity.AuthIdentity{}).Error
}
func (s *AuthStore) Session(hash string) (entity.AuthSession, error) {
	var v entity.AuthSession
	err := s.query().First(&v, "secret_hash = ?", hash).Error
	return v, authErr(err)
}
func (s *AuthStore) SaveSession(v entity.AuthSession) error { return authErr(s.db.Save(&v).Error) }
func (s *AuthStore) Sessions(user uuid.UUID) ([]entity.AuthSession, error) {
	var v []entity.AuthSession
	err := s.db.Where("user_id = ? AND revoked_at IS NULL", user).Order("created_at DESC").Find(&v).Error
	return v, err
}
func (s *AuthStore) RevokeSessions(user, except uuid.UUID, now time.Time) error {
	return s.db.Model(&entity.AuthSession{}).Where("user_id = ? AND id <> ? AND revoked_at IS NULL", user, except).Update("revoked_at", now).Error
}
func (s *AuthStore) Action(hash string) (entity.AuthAction, error) {
	var a entity.AuthAction
	err := s.query().First(&a, "hash = ?", hash).Error
	return a, authErr(err)
}
func (s *AuthStore) SaveAction(a entity.AuthAction) error { return authErr(s.db.Save(&a).Error) }
func (s *AuthStore) InvalidateActions(user uuid.UUID, purpose string, now time.Time) error {
	q := s.db.Model(&entity.AuthAction{}).Where("user_id = ? AND used_at IS NULL", user)
	if purpose != "" {
		q = q.Where("purpose = ?", purpose)
	}
	if err := s.db.Model(&entity.AuthMail{}).Where("action_id IN (?) AND sent_at IS NULL", q.Select("id")).Updates(map[string]interface{}{"payload": nil, "recipient": "", "expires_at": now}).Error; err != nil {
		return err
	}
	q = s.db.Model(&entity.AuthAction{}).Where("user_id = ? AND used_at IS NULL", user)
	if purpose != "" {
		q = q.Where("purpose = ?", purpose)
	}
	return q.Update("used_at", now).Error
}
func (s *AuthStore) QueueMail(m entity.AuthMail) error { return s.db.Create(&m).Error }

// Auth mail without an action, such as a password-change notification, remains eligible.
const deliverableAuthMailAction = `(action_id IS NULL OR EXISTS (
	SELECT 1 FROM auth_actions
	WHERE auth_actions.id = auth_mails.action_id AND used_at IS NULL AND expires_at > ?
))`

func (s *AuthStore) ClaimMail(now time.Time) (entity.AuthMail, error) {
	var m entity.AuthMail
	err := s.db.Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("sent_at IS NULL AND expires_at > ? AND next_attempt_at <= ?", now, now).
			Where("payload IS NOT NULL AND recipient <> ''").
			Where(deliverableAuthMailAction, now).
			Order("next_attempt_at").First(&m).Error
		if err != nil {
			return err
		}
		m.NextAttemptAt = now.Add(2 * time.Minute)
		m.Attempts++
		m.LeaseID = uuid.New()
		return tx.Save(&m).Error
	})
	return m, authErr(err)
}

// CleanupMail scrubs a bounded batch separately from claiming delivery work.
func (s *AuthStore) CleanupMail(ctx context.Context, now time.Time) error {
	db := s.db.WithContext(ctx)
	batch := db.Model(&entity.AuthMail{}).Select("id").
		Where("sent_at IS NULL AND (payload IS NOT NULL OR recipient <> '')").
		Where("(expires_at <= ? OR NOT "+deliverableAuthMailAction+")", now, now).
		Order("expires_at, id").Limit(100).
		Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
	return db.Model(&entity.AuthMail{}).Where("id IN (?)", batch).Updates(map[string]interface{}{
		"payload": nil, "recipient": "", "expires_at": gorm.Expr("LEAST(expires_at, ?)", now),
	}).Error
}

func (s *AuthStore) SaveMail(m entity.AuthMail) error {
	updates := map[string]interface{}{"payload": m.Payload, "next_attempt_at": m.NextAttemptAt, "attempts": m.Attempts, "sent_at": m.SentAt, "expires_at": m.ExpiresAt}
	if m.SentAt != nil || !time.Now().Before(m.ExpiresAt) {
		updates["payload"] = nil
		updates["recipient"] = ""
	}
	return s.db.Model(&entity.AuthMail{}).Where("id = ? AND lease_id = ? AND sent_at IS NULL AND expires_at > ?", m.ID, m.LeaseID, time.Now()).Updates(updates).Error
}

func (s *AuthStore) SessionByID(id uuid.UUID) (entity.AuthSession, error) {
	var v entity.AuthSession
	err := s.query().First(&v, "id = ?", id).Error
	return v, authErr(err)
}

func (s *AuthStore) MigrationDecision(id uuid.UUID) (entity.AuthMigrationDecision, error) {
	var v entity.AuthMigrationDecision
	err := s.query().First(&v, "user_id = ?", id).Error
	return v, authErr(err)
}

func (s *AuthStore) RecordMigrationDecision(v entity.AuthMigrationDecision) error {
	return authErr(s.db.Create(&v).Error)
}
