package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ITransportsExhaustedError allows callers to receive the earliest reset time when all transports are exhausted.
type ITransportsExhaustedError interface {
	error
	SetEarliestReset(time.Time)
	GetEarliestReset() time.Time
	Is(error) bool
	As(any) bool
}

// WaitOnResetTripper wraps a base RoundTripper and, when the base returns
// a matching error, records the reset time to gate subsequent requests.
type WaitOnResetTripper struct {
	base    http.RoundTripper
	mu      sync.RWMutex
	resetAt time.Time
}

// NewWaitOnResetTripper constructs a WaitOnResetTripper with required components.
func NewWaitOnResetTripper(base http.RoundTripper) *WaitOnResetTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &WaitOnResetTripper{base: base}
}

func (w *WaitOnResetTripper) storeReset(t time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.resetAt = t
}

func (w *WaitOnResetTripper) currentReset() time.Time {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.resetAt
}

// RoundTrip delegates to the base transport and, when the configured error is
// encountered, records the reset time and returns the original error.
func (w *WaitOnResetTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	if reset := w.currentReset(); !reset.IsZero() && time.Now().Before(reset) {
		if deadline, ok := r.Context().Deadline(); ok && deadline.Before(reset) {
			body := fmt.Sprintf("rate limit resets at %s (unix=%d)", reset.UTC().Format(time.RFC3339), reset.UTC().Unix())
			return &http.Response{
				Status:     http.StatusText(http.StatusTooManyRequests),
				StatusCode: http.StatusTooManyRequests,
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    r,
				Header: http.Header{
					"X-Ratelimit-Remaining": []string{"0"},
					"X-Ratelimit-Reset":     []string{strconv.FormatInt(reset.UTC().Unix(), 10)},
					"X-Response-From":       []string{"WaitOnResetTripper"},
				},
			}, nil
		}
	}

	resp, err := w.base.RoundTrip(r)
	if err == nil {
		return resp, nil
	}

	var te ITransportsExhaustedError
	if errors.As(err, &te) {
		reset := te.GetEarliestReset()
		if !reset.IsZero() {
			w.storeReset(reset)
		}
		return nil, err
	}

	return nil, err
}
