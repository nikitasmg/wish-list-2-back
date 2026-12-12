package mailer

import (
	"context"
	"fmt"
	"net/textproto"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFailureInfoKeepsOnlySafeSMTPMetadata(t *testing.T) {
	raw := &textproto.Error{Code: 554, Msg: "private@example.org token=secret\ninjected log"}
	err := fmt.Errorf("wrapper: %w", deliveryFailure("sender", raw))
	stage, code, timeout := FailureInfo(err)
	require.Equal(t, "sender", stage)
	require.Equal(t, 554, code)
	require.False(t, timeout)
	require.ErrorIs(t, err, raw)
	stage, code, timeout = FailureInfo(deliveryFailure("untrusted-secret", &textproto.Error{Code: 999, Msg: "secret"}))
	require.Equal(t, "send", stage)
	require.Zero(t, code)
	require.False(t, timeout)
	_, _, timeout = FailureInfo(deliveryFailure("connect", context.DeadlineExceeded))
	require.True(t, timeout)
}
