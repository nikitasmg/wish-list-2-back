package entity

import (
	"github.com/google/uuid"
	"time"
)

type AuthAccount struct {
	Origin                 string
	TermsAcceptedAt        *time.Time
	UserID                 uuid.UUID `gorm:"primaryKey"`
	Email                  *string   `gorm:"uniqueIndex"`
	PendingEmail           *string
	RegistrationReturnTo   string
	RegistrationPending    bool
	GiftEmailNotifications bool
	SecurityNoticeVersion  int
	Version                int
}

type AuthIdentity struct {
	Subject string    `gorm:"primaryKey"`
	UserID  uuid.UUID `gorm:"uniqueIndex;not null"`
}

type AuthSession struct {
	ID         uuid.UUID  `gorm:"primaryKey"`
	UserID     *uuid.UUID `gorm:"index"`
	SecretHash string     `gorm:"uniqueIndex;not null"`
	CSRFHash   string
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
	RevokedAt  *time.Time
	Browser    string
}

type AuthAction struct {
	ID        uuid.UUID  `gorm:"primaryKey"`
	UserID    *uuid.UUID `gorm:"index"`
	SessionID uuid.UUID  `gorm:"index"`
	Hash      string     `gorm:"uniqueIndex;not null"`
	Purpose   string
	Target    string
	Version   int
	ExpiresAt time.Time
	UsedAt    *time.Time
}

type AuthMail struct {
	GiftPresentID *uuid.UUID `gorm:"index"`
	GiftEventID   *uuid.UUID `gorm:"uniqueIndex:gift_delivery"`
	LeaseID       uuid.UUID
	ActionID      *uuid.UUID `gorm:"index"`
	ID            uuid.UUID  `gorm:"primaryKey"`
	UserID        uuid.UUID  `gorm:"index;uniqueIndex:gift_delivery"`
	Recipient     string
	Payload       []byte
	ExpiresAt     time.Time
	NextAttemptAt time.Time
	Attempts      int
	SentAt        *time.Time
}

type AuthMigrationDecision struct {
	UserID     uuid.UUID `gorm:"primaryKey"`
	Kind       string
	Subject    string
	Evidence   string
	ReviewedAt time.Time
}
