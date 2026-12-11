package app

import (
	"bytes"
	"context"
	"github.com/stretchr/testify/require"
	"main/config"
	"testing"
)

func TestAuthAuditDoesNotExposeConnectionErrors(t *testing.T) {
	var out bytes.Buffer
	err := WriteAuthAudit(context.Background(), config.DBConfig{Host: "private-db.example", Port: "invalid-port", User: "private-user", Password: "PRIVATE-DB-SECRET", DBName: "private-db", SSLMode: "disable"}, &out)
	require.EqualError(t, err, "auth audit: database unavailable")
	require.Empty(t, out.String())
}
