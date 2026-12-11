package auth

import (
	"context"
	"errors"
	"main/internal/entity"
	"main/internal/repo"
	"testing"
)

type failingAuthStore struct {
	repo.AuthStore
	failure error
}

func (s failingAuthStore) Transact(_ context.Context, fn func(repo.AuthStore) error) error {
	return fn(s)
}
func (s failingAuthStore) Session(string) (entity.AuthSession, error) {
	return entity.AuthSession{}, s.failure
}
func TestSettingsPreservesStoreOutage(t *testing.T) {
	down := errors.New("store unavailable")
	service, err := New(failingAuthStore{failure: down}, Config{AppURL: "http://localhost:3000"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Settings(context.Background(), "session")
	if !errors.Is(err, down) {
		t.Fatalf("infrastructure error became credentials error: %v", err)
	}
}
