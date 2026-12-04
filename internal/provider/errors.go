package provider

import (
	"errors"
	"fmt"
	"time"
)

// The error kinds (docs/adr/004). Check them with errors.Is.
var (
	ErrTransient         = errors.New("temporary provider failure; the operator will retry")
	ErrRateLimited       = errors.New("provider rate limit reached; the operator will retry later")
	ErrUnauthorized      = errors.New("provider denied access; check that the audit credential is valid and read-only")
	ErrNotFound          = errors.New("the provider does not know this credential identifier")
	ErrUnsupported       = errors.New("the provider does not support this kind of evidence")
	ErrRetentionExceeded = errors.New("the requested window is longer than the provider keeps records")
	ErrInvalidRequest    = errors.New("invalid observation request")
)

// Error carries one of the kinds above. Its text is fixed: it names the provider,
// the operation and the kind, and never prints Cause. Cause is for errors.Is and
// errors.As, and must already be sanitised by the adapter.
type Error struct {
	Kind       error
	Provider   string
	Operation  string
	RetryAfter time.Duration // set for ErrTransient and ErrRateLimited when known
	Cause      error
}

// NewError builds an Error.
func NewError(kind error, providerName, operation string, cause error) *Error {
	return &Error{Kind: kind, Provider: providerName, Operation: operation, Cause: cause}
}

func (e *Error) Error() string {
	return fmt.Sprintf("provider %s: %s: %v", e.Provider, e.Operation, e.Kind)
}

// Unwrap lets errors.Is and errors.As see both the kind and the cause.
func (e *Error) Unwrap() []error {
	if e.Cause == nil {
		return []error{e.Kind}
	}
	return []error{e.Kind, e.Cause}
}

// RetryAfter returns how long to wait before retrying, if the provider said.
func RetryAfter(err error) (time.Duration, bool) {
	var pe *Error
	if errors.As(err, &pe) && pe.RetryAfter > 0 {
		return pe.RetryAfter, true
	}
	return 0, false
}
