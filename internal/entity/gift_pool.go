package entity

import (
	"github.com/google/uuid"
	"time"
)

const MaxGiftAmount int64 = 10000000000 // kopecks, 100 million RUB

// GiftPool is never serialized into public present responses.
type GiftPool struct {
	PresentID uuid.UUID `gorm:"primaryKey"`
	Enabled   bool
	Target    int64  `gorm:"not null;check:gift_target,target > 0"`
	Status    string `gorm:"not null;default:'open'"`
	Organizer *uuid.UUID
	OfferedTo *uuid.UUID
	ChatURL   string
}
type GiftMember struct {
	PresentID uuid.UUID `gorm:"primaryKey"`
	UserID    uuid.UUID `gorm:"primaryKey"`
	Pledged   int64     `gorm:"not null;default:0;check:gift_pledged,pledged >= 0"`
	Received  int64     `gorm:"not null;default:0;check:gift_received,received >= 0 AND received <= pledged"`
}
type GiftMemberView struct {
	UserID      uuid.UUID `json:"userId"`
	Name        string    `json:"name"`
	CanOrganize bool      `json:"canOrganize"`
	Pledged     *int64    `json:"pledged,omitempty"`
	Received    *int64    `json:"received,omitempty"`
}
type GiftRoom struct {
	PresentID uuid.UUID        `json:"presentId"`
	Target    int64            `json:"target"`
	Status    string           `json:"status"`
	Organizer *uuid.UUID       `json:"organizer"`
	OfferedTo *uuid.UUID       `json:"offeredTo"`
	ChatURL   string           `json:"chatUrl"`
	Total     int64            `json:"total"`
	Members   []GiftMemberView `json:"members"`
}

// GiftEvent is the transactional outbox event. It contains no amounts or chat URL.
type GiftEvent struct {
	ID        uuid.UUID `gorm:"primaryKey"`
	PresentID uuid.UUID `gorm:"index;not null"`
	Kind      string    `gorm:"not null"`
	CreatedAt time.Time
}
