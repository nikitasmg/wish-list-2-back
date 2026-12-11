package persistent

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"main/internal/entity"
	"main/internal/repo"
)

var ErrGiftHidden = errors.New("сбор недоступен")
var ErrGiftConflict = errors.New("действие недоступно: обновите сбор; организатору нужна подтверждённая почта")
var ErrGiftInvalid = errors.New("проверьте сумму или ссылку Telegram")

const MaxGiftAmount int64 = 10000000000 // kopecks, 100 million RUB

type GiftQueue func(repo.AuthStore, uuid.UUID, uuid.UUID, uuid.UUID, string) error
type GiftStore struct {
	db    *gorm.DB
	queue GiftQueue
}

func NewGiftStore(db *gorm.DB, queue GiftQueue) *GiftStore {
	return &GiftStore{db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}), queue}
}
func MigrateGifts(db *gorm.DB) error {
	return db.AutoMigrate(&entity.GiftPool{}, &entity.GiftMember{}, &entity.GiftEvent{})
}

var telegramPath = regexp.MustCompile(`^/(\+[A-Za-z0-9_-]{8,128}|joinchat/[A-Za-z0-9_-]{8,128}|[A-Za-z][A-Za-z0-9_]{3,31})$`)

func ValidGiftChat(raw string) bool {
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == "t.me" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && u.RawPath == "" && telegramPath.MatchString(u.Path)
}

// All room mutations lock the present first, so joins/claims/transfers are serialized.
func giftPresent(tx *gorm.DB, id uuid.UUID) (PresentModel, WishlistModel, error) {
	var p PresentModel
	var w WishlistModel
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&p, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return p, w, ErrGiftHidden
		}
		return p, w, err
	}
	if err := tx.First(&w, "id = ?", p.WishlistID).Error; err != nil {
		return p, w, ErrGiftHidden
	}
	return p, w, nil
}
func (s *GiftStore) Configure(ctx context.Context, id, user uuid.UUID, enabled bool, target int64) error {
	if target <= 0 || target > MaxGiftAmount {
		return ErrGiftInvalid
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, w, err := giftPresent(tx, id)
		if err != nil {
			return err
		}
		if w.UserID != user {
			return ErrGiftHidden
		}
		// Only this owner-selected mode is public. It does not depend on room state.
		if err = tx.Model(&PresentModel{}).Where("id = ?", id).Update("pool_configured", true).Error; err != nil {
			return err
		}
		var g entity.GiftPool
		err = tx.First(&g, "present_id = ?", id).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return tx.Create(&entity.GiftPool{PresentID: id, Enabled: enabled, Target: target, Status: "open"}).Error
		}
		if err != nil {
			return err
		}
		changed := g.Target != target
		g.Enabled = enabled
		g.Target = target
		if err = tx.Save(&g).Error; err != nil {
			return err
		}
		if changed {
			return s.event(tx, g, "goal_changed")
		}
		return nil
	})
}
func (s *GiftStore) Configuration(ctx context.Context, id, user uuid.UUID) (bool, int64, error) {
	var enabled bool
	var target int64
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, w, err := giftPresent(tx, id)
		if err != nil {
			return err
		}
		if w.UserID != user {
			return ErrGiftHidden
		}
		var g entity.GiftPool
		err = tx.First(&g, "present_id = ?", id).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		enabled, target = g.Enabled, g.Target
		return err
	})
	return enabled, target, err
}
func verified(tx *gorm.DB, id uuid.UUID) bool {
	var a entity.AuthAccount
	return tx.First(&a, "user_id = ?", id).Error == nil && a.Email != nil
}
func (s *GiftStore) event(tx *gorm.DB, g entity.GiftPool, kind string) error {
	event := uuid.New()
	if err := tx.Create(&entity.GiftEvent{ID: event, PresentID: g.PresentID, Kind: kind}).Error; err != nil {
		return err
	}
	if s.queue == nil {
		return nil
	}
	var members []entity.GiftMember
	if err := tx.Where("present_id = ?", g.PresentID).Find(&members).Error; err != nil {
		return err
	}
	for _, m := range members {
		if err := s.queue(NewAuthStore(tx), m.UserID, g.PresentID, event, kind); err != nil {
			return err
		}
	}
	return nil
}

// Act never accepts an owner, including read requests. No pool data is copied into presents.
func (s *GiftStore) Act(ctx context.Context, id, user uuid.UUID, action string, amount int64, other uuid.UUID, chat string) (*entity.GiftRoom, error) {
	var result *entity.GiftRoom
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		p, w, err := giftPresent(tx, id)
		if err != nil {
			return err
		}
		if w.UserID == user {
			return ErrGiftHidden
		}
		var g entity.GiftPool
		if err = tx.First(&g, "present_id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrGiftHidden
			}
			return err
		}
		var m entity.GiftMember
		memberErr := tx.First(&m, "present_id = ? AND user_id = ?", id, user).Error
		member := memberErr == nil
		if memberErr != nil && !errors.Is(memberErr, gorm.ErrRecordNotFound) {
			return memberErr
		}
		if !member && action != "join" {
			return ErrGiftHidden
		}
		if action != "read" && (g.Status != "open" || p.Gifted) {
			return ErrGiftConflict
		}
		event := ""
		switch action {
		case "read":
		case "join":
			if !member {
				if !g.Enabled || p.Reserved {
					return ErrGiftHidden
				}
				var count int64
				if err = tx.Model(&entity.GiftMember{}).Where("present_id = ?", id).Count(&count).Error; err != nil {
					return err
				}
				if count >= 100 {
					return ErrGiftConflict
				}
				m = entity.GiftMember{PresentID: id, UserID: user}
				if err = tx.Create(&m).Error; err != nil {
					return err
				}
				event = "member_joined"
			}
		case "leave":
			if (g.Organizer != nil && *g.Organizer == user) || m.Received > 0 {
				return ErrGiftConflict
			}
			if err = tx.Delete(&m).Error; err != nil {
				return err
			}
			if g.OfferedTo != nil && *g.OfferedTo == user {
				g.OfferedTo = nil
			}
			event = "member_left"
		case "claim":
			if g.Organizer != nil || !verified(tx, user) {
				return ErrGiftConflict
			}
			g.Organizer = &user
			event = "organizer_changed"
		case "pledge":
			if amount < m.Received || amount < 0 || amount > MaxGiftAmount {
				return ErrGiftInvalid
			}
			m.Pledged = amount
			if err = tx.Save(&m).Error; err != nil {
				return err
			}
		case "confirm":
			if g.Organizer == nil || *g.Organizer != user {
				return ErrGiftHidden
			}
			var target entity.GiftMember
			if err = tx.First(&target, "present_id = ? AND user_id = ?", id, other).Error; err != nil {
				return ErrGiftConflict
			}
			if amount < 0 || amount > target.Pledged {
				return ErrGiftInvalid
			}
			target.Received = amount
			if err = tx.Save(&target).Error; err != nil {
				return err
			}
		case "offer":
			if g.Organizer == nil || *g.Organizer != user {
				return ErrGiftHidden
			}
			var n int64
			if err = tx.Model(&entity.GiftMember{}).Where("present_id = ? AND user_id = ?", id, other).Count(&n).Error; err != nil {
				return err
			}
			if n != 1 || other == user || other == w.UserID || !verified(tx, other) {
				return ErrGiftConflict
			}
			g.OfferedTo = &other
		case "accept":
			if g.OfferedTo == nil || *g.OfferedTo != user || !verified(tx, user) {
				return ErrGiftConflict
			}
			g.Organizer = &user
			g.OfferedTo = nil
			event = "organizer_changed"
		case "chat":
			if g.Organizer == nil || *g.Organizer != user {
				return ErrGiftHidden
			}
			if !ValidGiftChat(chat) {
				return ErrGiftInvalid
			}
			g.ChatURL = chat
		case "complete", "cancel":
			if g.Organizer == nil || *g.Organizer != user {
				return ErrGiftHidden
			}
			g.Status = map[string]string{"complete": "completed", "cancel": "cancelled"}[action]
			g.OfferedTo = nil
			event = g.Status
		default:
			return ErrGiftInvalid
		}
		if action != "read" {
			if err = tx.Save(&g).Error; err != nil {
				return err
			}
		}
		if event != "" {
			if err = s.event(tx, g, event); err != nil {
				return err
			}
		}
		if action == "leave" {
			return nil
		}
		out := entity.GiftRoom{PresentID: id, Target: g.Target, Status: g.Status, Organizer: g.Organizer, OfferedTo: g.OfferedTo, ChatURL: g.ChatURL, Members: []entity.GiftMemberView{}}
		var members []entity.GiftMember
		if err = tx.Where("present_id = ?", id).Order("user_id").Find(&members).Error; err != nil {
			return err
		}
		for _, x := range members {
			var u UserModel
			if err = tx.First(&u, "id = ?", x.UserID).Error; err != nil {
				return err
			}
			name := strings.TrimSpace(u.DisplayName)
			if name == "" {
				name = "Участник"
			} // legacy login can be an email or Telegram ID
			v := entity.GiftMemberView{UserID: x.UserID, Name: name, CanOrganize: verified(tx, x.UserID)}
			if x.UserID == user || (g.Organizer != nil && *g.Organizer == user) {
				pledged, received := x.Pledged, x.Received
				v.Pledged = &pledged
				v.Received = &received
			}
			out.Total += x.Received
			out.Members = append(out.Members, v)
		}
		result = &out
		return nil
	})
	return result, err
}

// Resolve the current verified address immediately before SMTP, never the queued snapshot.
func (s *AuthStore) GiftMailRecipient(m entity.AuthMail) (string, error) {
	if m.GiftPresentID == nil {
		return "", ErrGiftHidden
	}
	var email string
	q := s.db.Raw(`SELECT a.email FROM auth_accounts a
 JOIN gift_members gm ON gm.user_id=a.user_id AND gm.present_id=?
 JOIN presents p ON p.id=gm.present_id JOIN wishlists w ON w.id=p.wishlist_id
 WHERE a.user_id=? AND a.email IS NOT NULL AND a.gift_email_notifications=true AND w.user_id<>a.user_id`, *m.GiftPresentID, m.UserID).Scan(&email)
	return email, q.Error
}
