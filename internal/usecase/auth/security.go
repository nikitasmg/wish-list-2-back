package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalid     = errors.New("данные недействительны или срок действия истёк")
	ErrCredentials = errors.New("неверный логин или пароль")
	ErrConflict    = errors.New("невозможно выполнить действие: данные уже используются")
	ErrUnavailable = errors.New("сервис временно недоступен")
	ErrReauth      = errors.New("подтвердите личность повторно")
	ErrUnverified  = errors.New("сначала подтвердите почту")
)

const PasswordPolicyMessage = "Пароль должен содержать не менее 8 символов, включая заглавную и строчную латинские буквы. Максимум 72 байта UTF-8."

var ErrPasswordPolicy = fmt.Errorf("%w: %s", ErrInvalid, PasswordPolicyMessage)

func ValidatePassword(password string) error {
	if len(password) > 72 || !utf8.ValidString(password) || utf8.RuneCountInString(password) < 8 {
		return ErrPasswordPolicy
	}

	var hasUpper, hasLower bool
	for _, char := range password {
		hasUpper = hasUpper || ('A' <= char && char <= 'Z')
		hasLower = hasLower || ('a' <= char && char <= 'z')
		if hasUpper && hasLower {
			return nil
		}
	}
	return ErrPasswordPolicy
}

func NormalizeEmail(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Address != value || len(value) > 254 || !strings.Contains(value, ".") {
		return "", ErrInvalid
	}
	return value, nil
}

func NewSecret() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func SecretHash(value string) string {
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:])
}

func SessionValid(lastSeen, expires time.Time, revoked *time.Time, now time.Time, idle time.Duration) bool {
	return revoked == nil && now.Before(expires) && now.Before(lastSeen.Add(idle))
}

var ErrConsentRequired = errors.New("для нового аккаунта подтвердите согласие на странице регистрации")

func PasswordConfigured(hash string) bool { _, err := bcrypt.Cost([]byte(hash)); return err == nil }
