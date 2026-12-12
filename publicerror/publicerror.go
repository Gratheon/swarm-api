// Package publicerror provides errors whose messages are safe to show to API clients.
package publicerror

import "fmt"

// Error carries a message that has been reviewed as user-safe.
// Only use it for reviewed domain/input messages; never wrap storage, driver
// or other internal errors in it.
type Error struct {
	message string
}

// New returns a public error with a fixed, reviewed message.
func New(message string) *Error {
	return &Error{message: message}
}

// Errorf returns a public error with a formatted message. Arguments must be
// user-safe values (never internal error text).
func Errorf(format string, args ...any) *Error {
	return &Error{message: fmt.Sprintf(format, args...)}
}

func (e *Error) Error() string {
	return e.message
}
