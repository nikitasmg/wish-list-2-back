package repo

import (
	"context"
	"github.com/google/uuid"
	"main/internal/entity"
	"time"
)

// AuthStore serializes account changes and consumes one-time actions in a transaction.
// Every method used within Transact shares its transaction and context.
type AuthStore interface {
	Transact(context.Context, func(AuthStore) error) error
	User(uuid.UUID) (entity.User, error)
	LegacyUser(string) (entity.User, error)
	CreateUser(entity.User) error
	SetPassword(uuid.UUID, string) error
	Account(uuid.UUID) (entity.AuthAccount, error)
	EmailAccount(string, bool) (entity.AuthAccount, error)
	SaveAccount(entity.AuthAccount) error
	Identity(string) (entity.AuthIdentity, error)
	MigrationDecision(uuid.UUID) (entity.AuthMigrationDecision, error)
	PutIdentity(entity.AuthIdentity) error
	RemoveIdentity(uuid.UUID) error
	UserIdentity(uuid.UUID) (entity.AuthIdentity, error)
	Session(string) (entity.AuthSession, error)
	SessionByID(uuid.UUID) (entity.AuthSession, error)
	SaveSession(entity.AuthSession) error
	Sessions(uuid.UUID) ([]entity.AuthSession, error)
	RevokeSessions(uuid.UUID, uuid.UUID, time.Time) error
	Action(string) (entity.AuthAction, error)
	SaveAction(entity.AuthAction) error
	InvalidateActions(uuid.UUID, string, time.Time) error
	QueueMail(entity.AuthMail) error
	ClaimMail(time.Time) (entity.AuthMail, error)
	CleanupMail(context.Context, time.Time) error
	SaveMail(entity.AuthMail) error
}
