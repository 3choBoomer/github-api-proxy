package main

import "time"

// TransportsExhaustedError implements ITransportsExhaustedError to surface
// the earliest reset time when all transports are exhausted.
type TransportsExhaustedError struct {
	earliestReset time.Time
}

func NewTransportsExhaustedError(reset time.Time) ITransportsExhaustedError {
	return &TransportsExhaustedError{earliestReset: reset}
}

func (e *TransportsExhaustedError) Error() string {
	if e.earliestReset.IsZero() {
		return "transports exhausted"
	}
	return "transports exhausted until " + e.earliestReset.UTC().Format(time.RFC3339)
}

func (e *TransportsExhaustedError) SetEarliestReset(t time.Time) {
	e.earliestReset = t
}

func (e *TransportsExhaustedError) GetEarliestReset() time.Time {
	return e.earliestReset
}

func (e *TransportsExhaustedError) Is(target error) bool {
	_, ok := target.(*TransportsExhaustedError)
	return ok
}

func (e *TransportsExhaustedError) As(target any) bool {
	if t, ok := target.(**TransportsExhaustedError); ok {
		*t = e
		return true
	}
	return false
}
