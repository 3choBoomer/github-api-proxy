package proxy

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	primary "github.com/gofri/go-github-ratelimit/v2/github_ratelimit/github_primary_ratelimit"
)

func TestHandleProxyErrorRateLimitWithResponse(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://example.com/api", nil)
	reset := time.Now().Add(time.Minute)

	upstreamResp := &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header: http.Header{
			"X-RateLimit-Remaining": []string{"0"},
			"X-RateLimit-Reset":     []string{"123"},
		},
		Body:    io.NopCloser(strings.NewReader("rate limited")),
		Request: req,
	}

	err := &primary.RateLimitReachedError{
		ResetTime: &reset,
		Request:   req,
		Response:  upstreamResp,
		Category:  primary.ResourceCategory("core"),
	}

	rr := httptest.NewRecorder()
	handleProxyError(rr, req, err)

	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected status %d, got %d", http.StatusTooManyRequests, rr.Code)
	}
	if got := rr.Header().Get("X-RateLimit-Remaining"); got != "0" {
		t.Fatalf("unexpected remaining header: %q", got)
	}
	if got := rr.Header().Get("X-RateLimit-Reset"); got != "123" {
		t.Fatalf("unexpected reset header: %q", got)
	}
	if body := rr.Body.String(); body != "rate limited" {
		t.Fatalf("unexpected body: %q", body)
	}
}

func TestHandleProxyErrorRateLimitWithoutResponse(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://example.com/api", nil)
	reset := time.Now().Add(time.Minute)

	err := &primary.RateLimitReachedError{
		ResetTime: &reset,
		Request:   req,
		Category:  primary.ResourceCategory("core"),
	}

	rr := httptest.NewRecorder()
	handleProxyError(rr, req, err)

	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected status %d, got %d", http.StatusTooManyRequests, rr.Code)
	}
	if rr.Body.Len() != 0 {
		t.Fatalf("expected empty body, got %q", rr.Body.String())
	}
}

func TestHandleProxyErrorGeneric(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://example.com/api?foo=bar", nil)
	err := errors.New("boom")

	rr := httptest.NewRecorder()
	handleProxyError(rr, req, err)

	if rr.Code != http.StatusBadGateway {
		t.Fatalf("expected status %d, got %d", http.StatusBadGateway, rr.Code)
	}

	var payload struct {
		Error        string `json:"error"`
		RequestedUrl string `json:"requested_url"`
	}
	if decodeErr := json.Unmarshal(rr.Body.Bytes(), &payload); decodeErr != nil {
		t.Fatalf("failed to decode body: %v", decodeErr)
	}
	if payload.Error != "boom" {
		t.Fatalf("unexpected error field: %q", payload.Error)
	}
	if payload.RequestedUrl != req.URL.String() {
		t.Fatalf("unexpected requested_url: %q", payload.RequestedUrl)
	}
}
