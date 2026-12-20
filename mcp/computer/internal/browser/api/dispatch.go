package api

import "errors"

// BeforeInput marks a failure at a point where the driver can prove it has
// not attempted input. The absence of a success response proves nothing.
func BeforeInput(err error) error {
	if err == nil {
		return nil
	}
	return &beforeInputError{err}
}

type beforeInputError struct{ error }

func (e *beforeInputError) Unwrap() error { return e.error }

func InputNotDispatched(err error) bool {
	var before *beforeInputError
	return errors.As(err, &before)
}
