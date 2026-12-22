// Package errs is the error of a business rule: what the API answers for it.
package errs

import (
	"errors"
	"fmt"
)

// Error has the status, the message and the i18n code of the answer.
type Error struct {
	Status        int
	Message, I18n string
}

func (e *Error) Error() string { return e.Message }

// New is a business error.
func New(status int, i18n, format string, a ...any) *Error {
	if len(a) > 0 {
		format = fmt.Sprintf(format, a...)
	}
	return &Error{Status: status, Message: format, I18n: i18n}
}

// As returns the business error behind err, if any.
func As(err error) (*Error, bool) {
	var e *Error
	ok := errors.As(err, &e)
	return e, ok
}
