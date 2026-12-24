// Package provider is the outbound seam. Every transport that can deliver a
// message implements Provider; the outbox does not know which one it is.
package provider

import (
	"context"
	"errors"
	"fmt"
)

type Message struct {
	ID   string
	From string
	To   []string
	CC   []string
	BCC  []string
	Raw  []byte
	// LocalAddr optionally overrides the direct adapter's configured source
	// address for this handoff (chosen by warm-up schedules). Other providers
	// ignore it.
	LocalAddr string
}

type Provider interface {
	Name() string
	// Send returns the provider's message id. Errors are classified through Error.
	Send(ctx context.Context, msg Message) (string, error)
}

type Error struct {
	Transient bool
	Err       error
	// Recipient is set when the provider rejected one envelope recipient.
	Recipient string
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func Transient(err error) error {
	return &Error{Transient: true, Err: err}
}

func Permanent(err error) error {
	return &Error{Transient: false, Err: err}
}

func IsTransient(err error) bool {
	var pe *Error
	return errors.As(err, &pe) && pe.Transient
}

func IsPermanent(err error) bool {
	var pe *Error
	return errors.As(err, &pe) && !pe.Transient
}

func withRecipient(err error, recipient string) error {
	var pe *Error
	if !errors.As(err, &pe) {
		return err
	}
	clone := *pe
	clone.Recipient = recipient
	return &clone
}

// RejectedRecipient returns the envelope recipient named by a provider error,
// or an empty string when the failure was not recipient-specific.
func RejectedRecipient(err error) string {
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Recipient
	}
	return ""
}

func classifySMTP(code int, text string) error {
	err := fmt.Errorf("smtp %d %s", code, text)
	if code >= 400 && code < 500 {
		return Transient(err)
	}
	return Permanent(err)
}
