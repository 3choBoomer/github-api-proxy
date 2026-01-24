package transport

import (
	"net/http"
	"strconv"
	"time"

	"github.com/bored-engineer/github-api-proxy/metrics"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// LoggingTransport wraps a base transport to record Prometheus latency and structured logs.
type LoggingTransport struct {
	Base http.RoundTripper
}

func (t *LoggingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := t.Base.RoundTrip(req)
	duration := time.Since(start)
	if resp != nil {
		metrics.Latency.WithLabelValues(strconv.Itoa(resp.StatusCode)).Observe(duration.Seconds())
	}

	if req.URL.Path == "/rate_limit" {
		return resp, err
	}

	var evt *zerolog.Event
	if err != nil {
		evt = log.Error().Err(err)
	} else {
		evt = log.Info()
	}
	evt = evt.Dur("duration", duration)

	if req != nil {
		evt = evt.Str("method", req.Method)
		evt = evt.Str("url", req.URL.String())
		if req.RemoteAddr != "" {
			evt = evt.Str("remote_addr", req.RemoteAddr)
		}
		if userAgent := req.Header.Get("User-Agent"); userAgent != "" {
			evt = evt.Str("user_agent", userAgent)
		}
	}

	if resp != nil {
		evt = evt.Int("status", resp.StatusCode)
		if resp.ContentLength > 0 {
			evt = evt.Int64("size", resp.ContentLength)
		}
		if requestID := resp.Header.Get("X-Github-Request-Id"); requestID != "" {
			evt = evt.Str("request_id", requestID)
		}
		if mediaType := resp.Header.Get("X-Github-Media-Type"); mediaType != "" {
			evt = evt.Str("media_type", mediaType)
		}
		if contentType := resp.Header.Get("Content-Type"); contentType != "" {
			evt = evt.Str("content_type", contentType)
		}
		if remaining := resp.Header.Get("X-RateLimit-Remaining"); remaining != "" {
			if i, err := strconv.ParseUint(remaining, 10, 64); err == nil {
				evt = evt.Uint64("ratelimit_remaining", i)
			}
		}
		if resource := resp.Header.Get("X-RateLimit-Resource"); resource != "" {
			evt = evt.Str("ratelimit_resource", resource)
		}
	}

	evt.Msg("HTTP request")
	return resp, nil
}
