package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

type waitStubRoundTripper func(*http.Request) (*http.Response, error)

func (s waitStubRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return s(r) }

type exhaustedErr struct{ reset time.Time }

func (e *exhaustedErr) Error() string                { return "exhausted" }
func (e *exhaustedErr) SetEarliestReset(t time.Time) { e.reset = t }
func (e *exhaustedErr) GetEarliestReset() time.Time  { return e.reset }
func (e *exhaustedErr) Is(target error) bool {
	_, ok := target.(*exhaustedErr)
	return ok
}
func (e *exhaustedErr) As(target any) bool {
	if t, ok := target.(**exhaustedErr); ok {
		*t = e
		return true
	}
	return false
}

func TestWaitOnResetTripperFallback(t *testing.T) {
	resetAt := time.Now().Add(time.Minute)
	targetErr := &exhaustedErr{reset: resetAt}

	baseCalled := false

	w := NewWaitOnResetTripper(
		waitStubRoundTripper(func(r *http.Request) (*http.Response, error) {
			baseCalled = true
			return nil, targetErr
		}),
	)
	resp, err := w.RoundTrip(mustNewRequest())
	if !errors.Is(err, targetErr) {
		t.Fatalf("expected target error, got: %v", err)
	}
	if resp != nil {
		t.Fatalf("expected nil response on error match")
	}
	if !baseCalled {
		t.Fatalf("expected base to be called")
	}
}

func TestWaitOnResetTripperNonMatch(t *testing.T) {
	nonMatch := errors.New("other")

	w := NewWaitOnResetTripper(
		waitStubRoundTripper(func(r *http.Request) (*http.Response, error) {
			return nil, nonMatch
		}),
	)
	resp, err := w.RoundTrip(mustNewRequest())
	if err == nil || !errors.Is(err, nonMatch) {
		t.Fatalf("expected non-match error, got resp=%v err=%v", resp, err)
	}
}

func TestWaitOnResetTripperPassThroughSuccess(t *testing.T) {
	w := NewWaitOnResetTripper(
		waitStubRoundTripper(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader("created"))}, nil
		}),
	)
	resp, err := w.RoundTrip(mustNewRequest())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("unexpected status: %d", resp.StatusCode)
	}
}

func TestWaitOnResetTripperCustomErrorMatch(t *testing.T) {
	resetAt := time.Now().Add(time.Minute)

	w := NewWaitOnResetTripper(
		waitStubRoundTripper(func(r *http.Request) (*http.Response, error) {
			return nil, &exhaustedErr{reset: resetAt}
		}),
	)
	resp, err := w.RoundTrip(mustNewRequest())
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if resp != nil {
		t.Fatalf("expected nil response on error match")
	}
}

func TestWaitOnResetTripperDeadlineGate(t *testing.T) {
	resetAt := time.Now().Add(2 * time.Minute)
	errExhausted := &exhaustedErr{reset: resetAt}

	baseCalls := 0
	w := NewWaitOnResetTripper(
		waitStubRoundTripper(func(r *http.Request) (*http.Response, error) {
			baseCalls++
			if baseCalls == 1 {
				return nil, errExhausted
			}
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		}),
	)

	// First call captures reset from exhausted error.
	if _, err := w.RoundTrip(mustNewRequest()); err == nil {
		t.Fatalf("expected first call error")
	}

	// Deadline sooner than reset should short-circuit with 429 and skip base.
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(30*time.Second))
	defer cancel()
	reqSoon, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.com", nil)
	resp, err := w.RoundTrip(reqSoon)
	if err != nil {
		t.Fatalf("unexpected error on deadline gate: %v", err)
	}
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", resp.StatusCode)
	}
	if baseCalls != 1 {
		t.Fatalf("expected base not called on gated request; calls=%d", baseCalls)
	}

	// Deadline after reset should allow base to run.
	ctxLater, cancelLater := context.WithDeadline(context.Background(), resetAt.Add(time.Minute))
	defer cancelLater()
	reqLater, _ := http.NewRequestWithContext(ctxLater, http.MethodGet, "http://example.com", nil)
	resp, err = w.RoundTrip(reqLater)
	if err != nil {
		t.Fatalf("unexpected error on later request: %v", err)
	}
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected success status, got %d", resp.StatusCode)
	}
	if baseCalls != 2 {
		t.Fatalf("expected base to be called on later request; calls=%d", baseCalls)
	}
}

func TestWaitOnResetTripperZeroResetIgnored(t *testing.T) {
	baseCalls := 0
	w := NewWaitOnResetTripper(
		waitStubRoundTripper(func(r *http.Request) (*http.Response, error) {
			baseCalls++
			return nil, &exhaustedErr{}
		}),
	)

	// First call returns error with zero reset; should not gate future requests.
	if _, err := w.RoundTrip(mustNewRequest()); err == nil {
		t.Fatalf("expected error on first call")
	}

	req, _ := http.NewRequest(http.MethodGet, "http://example.com", nil)
	resp, err := w.RoundTrip(req)
	if err == nil || resp != nil {
		t.Fatalf("expected non-match error passthrough; resp=%v err=%v", resp, err)
	}
	if baseCalls != 2 {
		t.Fatalf("expected base called twice; got %d", baseCalls)
	}
}

func TestWaitOnResetTripperHeadersOnGate(t *testing.T) {
	resetAt := time.Now().Add(2 * time.Minute)
	errExhausted := &exhaustedErr{reset: resetAt}

	w := NewWaitOnResetTripper(
		waitStubRoundTripper(func(r *http.Request) (*http.Response, error) {
			return nil, errExhausted
		}),
	)

	// Seed reset
	w.RoundTrip(mustNewRequest())

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(30*time.Second))
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.com", nil)
	resp, err := w.RoundTrip(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get("X-Ratelimit-Remaining"); got != "0" {
		t.Fatalf("unexpected remaining header: %q", got)
	}
	if got := resp.Header.Get("X-Ratelimit-Reset"); got != strconv.FormatInt(resetAt.UTC().Unix(), 10) {
		t.Fatalf("unexpected reset header: %q", got)
	}
	if got := resp.Header.Get("X-Response-From"); got != "WaitOnResetTripper" {
		t.Fatalf("unexpected response-from header: %q", got)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	body := string(bodyBytes)
	if !strings.Contains(body, resetAt.UTC().Format(time.RFC3339)) {
		t.Fatalf("body did not surface reset time: %q", body)
	}
}

func TestWaitOnResetTripperConcreteError(t *testing.T) {
	resetAt := time.Now().Add(time.Minute)
	errExhausted := NewTransportsExhaustedError(resetAt)

	baseCalls := 0
	w := NewWaitOnResetTripper(
		waitStubRoundTripper(func(r *http.Request) (*http.Response, error) {
			baseCalls++
			return nil, errExhausted
		}),
	)

	resp, err := w.RoundTrip(mustNewRequest())
	if err == nil {
		t.Fatalf("expected error from concrete exhausted error")
	}
	if resp != nil {
		t.Fatalf("expected nil response when exhausted")
	}
	if baseCalls != 1 {
		t.Fatalf("expected one base call, got %d", baseCalls)
	}

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(30*time.Second))
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.com", nil)
	resp, err = w.RoundTrip(req)
	if err != nil {
		t.Fatalf("unexpected error on gated request: %v", err)
	}
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 status, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get("X-Ratelimit-Reset"); got != strconv.FormatInt(resetAt.UTC().Unix(), 10) {
		t.Fatalf("unexpected reset header: %q", got)
	}
}

func TestWaitOnResetTripperConstructorValidation(t *testing.T) {
	_ = NewWaitOnResetTripper(nil)
	base := waitStubRoundTripper(func(r *http.Request) (*http.Response, error) { return nil, nil })
	_ = NewWaitOnResetTripper(base)
}

func mustNewRequest() *http.Request {
	req, err := http.NewRequest("GET", "http://example.com", nil)
	if err != nil {
		panic(err)
	}
	return req
}
