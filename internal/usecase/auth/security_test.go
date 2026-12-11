package auth

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPasswordPolicy(t *testing.T) {
	cases := []struct {
		name     string
		password string
		valid    bool
	}{
		{name: "eight characters with both cases", password: "Abcdefgh", valid: true},
		{name: "unicode counts as characters", password: "Aaёж💡абв", valid: true},
		{name: "exactly seventy-two bytes", password: "Aa" + strings.Repeat("я", 35), valid: true},
		{name: "seven characters", password: "Abcdefg"},
		{name: "bytes do not count as characters", password: "Aaёж💡аб"},
		{name: "missing uppercase", password: "lowercase123"},
		{name: "missing lowercase", password: "UPPERCASE123"},
		{name: "non-Latin uppercase is not enough", password: "Жabcdefg"},
		{name: "non-Latin lowercase is not enough", password: "Aбвгдежз"},
		{name: "over seventy-two bytes", password: "Aaa" + strings.Repeat("я", 35)},
		{name: "invalid UTF-8", password: "Abcdefg\xff"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePassword(tc.password)
			if tc.valid && err != nil {
				t.Fatalf("valid password rejected: %v", err)
			}
			if !tc.valid && !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected validation error, got %v", err)
			}
		})
	}
}

func TestSecretsAreRandomAndHashed(t *testing.T) {
	a, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	if a == b || len(a) < 40 || SecretHash(a) == a {
		t.Fatal("unsafe secret")
	}
	if SecretHash(a) != SecretHash(a) {
		t.Fatal("unstable hash")
	}
}

func TestSessionExpiration(t *testing.T) {
	now := time.Now()
	if SessionValid(now.Add(-time.Hour), now.Add(time.Hour), nil, now, 14*24*time.Hour) != true {
		t.Fatal("valid session rejected")
	}
	if SessionValid(now.Add(-15*24*time.Hour), now.Add(time.Hour), nil, now, 14*24*time.Hour) {
		t.Fatal("idle session accepted")
	}
	if SessionValid(now, now, nil, now, 14*24*time.Hour) {
		t.Fatal("expired session accepted")
	}
	if SessionValid(now, now.Add(time.Hour), &now, now, 14*24*time.Hour) {
		t.Fatal("revoked session accepted")
	}
}

func TestSafeReturnToDropsSecrets(t *testing.T) {
	service, err := New(nil, Config{AppURL: "https://prosto-namekni.ru", ReturnOrigins: []string{"https://santa.prosto-namekni.ru"}})
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{"/wishlist?token=secret#token=other": "/wishlist", "https://santa.prosto-namekni.ru/rooms?t=secret": "https://santa.prosto-namekni.ru/rooms", "//foreign.example": "", "/\\foreign.example": "", "https://foreign.example/wishlist": ""}
	for input, want := range cases {
		if got := service.safeReturnTo(input); got != want {
			t.Errorf("safe return for %q: got %q want %q", input, got, want)
		}
	}
}
