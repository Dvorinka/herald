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
}

type Provider interface {
	Name() string
	// Send returns the provider's message id. Errors are classified through Error.
	Send(ctx context.Context, msg Message) (string, error)
}

type Error struct {
	Transient bool
	Err       error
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

func classifySMTP(code int, text string) error {
	err := fmt.Errorf("smtp %d %s", code, text)
	if code >= 400 && code < 500 {
		return Transient(err)
	}
	return Permanent(err)
}
