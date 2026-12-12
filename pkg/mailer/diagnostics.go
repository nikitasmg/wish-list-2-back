package mailer

import (
	"errors"
	"net"
	"net/textproto"
)

type deliveryError struct {
	stage string
	err   error
}

func (e *deliveryError) Error() string              { return "mailer: " + e.stage + ": " + e.err.Error() }
func (e *deliveryError) Unwrap() error              { return e.err }
func deliveryFailure(stage string, err error) error { return &deliveryError{stage: stage, err: err} }

// FailureInfo returns only allowlisted metadata. SMTP responses, errors, message
// contents, recipient addresses and credentials must never be logged verbatim.
func FailureInfo(err error) (stage string, code int, timeout bool) {
	stage = "send"
	var delivery *deliveryError
	if errors.As(err, &delivery) {
		switch delivery.stage {
		case "message", "connect", "hello", "starttls", "auth", "sender", "recipient", "data", "write", "accept":
			stage = delivery.stage
		}
	}
	var smtp *textproto.Error
	if errors.As(err, &smtp) && smtp.Code >= 100 && smtp.Code <= 599 {
		code = smtp.Code
	}
	var network net.Error
	if errors.As(err, &network) {
		timeout = network.Timeout()
	}
	return
}
