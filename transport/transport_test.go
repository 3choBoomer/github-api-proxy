package transport

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"os"
	"testing"

	"github.com/bored-engineer/github-api-proxy/metrics"
	ghratelimit "github.com/bored-engineer/github-rate-limit-http-transport"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"golang.org/x/oauth2"
)

type stubRoundTripper struct{}

func (stubRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	panic("unexpected RoundTrip call")
}

type stubTokenSource struct{ token string }

func (s *stubTokenSource) Token() (*oauth2.Token, error) {
	return &oauth2.Token{AccessToken: s.token}, nil
}

func TestMain(m *testing.M) {
	metrics.SetUpPrometheusMetrics(metrics.MetricsConfig{
		Namespace:                   "",
		Subsystem:                   "github",
		RemainingName:               "rate_limit_remaining",
		ResetName:                   "rate_limit_reset",
		TransportsExhaustedName:     "all_transports_exhausted",
		AbuseRateLimitTriggeredName: "abuse_rate_limit_triggered",
		LatencyName:                 "latency_seconds",
	})
	os.Exit(m.Run())
}

func TestConfigurePATTransport(t *testing.T) {
	metrics.RateLimitRemaining.Reset()
	metrics.RateLimitReset.Reset()

	tests := []struct {
		name        string
		input       string
		expectToken string
		expectID    string
	}{
		{"custom identifier", "id123:token-value", "token-value", "id123"},
		{"hashed identifier", "token-value", "token-value", hashToken("token-value")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := &stubRoundTripper{}
			got := configurePATTransport(tt.input, base, nil)
			if len(got) != 1 {
				t.Fatalf("expected one transport, got %d", len(got))
			}
			tr := got[0]
			oauthTr, ok := tr.Base.(*oauth2.Transport)
			if !ok {
				t.Fatalf("expected oauth2.Transport base, got %T", tr.Base)
			}
			if oauthTr.Base != base {
				t.Fatalf("expected provided base transport to be used")
			}
			token, err := oauthTr.Source.Token()
			if err != nil {
				t.Fatalf("token retrieval failed: %v", err)
			}
			if token.AccessToken != tt.expectToken {
				t.Fatalf("unexpected token: got %q want %q", token.AccessToken, tt.expectToken)
			}
			resource := ghratelimit.Resource("core")
			rate := &ghratelimit.Rate{Remaining: 42, Reset: 123}
			tr.Limits.Notify(&http.Response{}, resource, rate)
			if got := testutil.ToFloat64(metrics.RateLimitRemaining.WithLabelValues(tt.expectID, resource.String())); got != float64(rate.Remaining) {
				t.Fatalf("remaining gauge mismatch: got %v want %v", got, rate.Remaining)
			}
			if got := testutil.ToFloat64(metrics.RateLimitReset.WithLabelValues(tt.expectID, resource.String())); got != float64(rate.Reset) {
				t.Fatalf("reset gauge mismatch: got %v want %v", got, rate.Reset)
			}
		})
	}
}

func TestConfigureOAuthTransport(t *testing.T) {
	origBasic := authBasic
	defer func() { authBasic = origBasic }()

	metrics.RateLimitRemaining.Reset()
	metrics.RateLimitReset.Reset()

	base := &stubRoundTripper{}
	authTransport := &stubRoundTripper{}

	var gotID, gotSecret string
	authBasic = func(rt http.RoundTripper, clientID, clientSecret string) (http.RoundTripper, error) {
		if rt != base {
			t.Fatalf("unexpected base transport")
		}
		gotID, gotSecret = clientID, clientSecret
		return authTransport, nil
	}

	balancing := configureOAuthTransport("client-id:client-secret", base, nil)
	if len(balancing) != 1 {
		t.Fatalf("expected one transport, got %d", len(balancing))
	}

	tr := balancing[0]
	if tr.Base != authTransport {
		t.Fatalf("expected auth transport to be used")
	}
	if gotID != "client-id" || gotSecret != "client-secret" {
		t.Fatalf("unexpected credentials captured: %q/%q", gotID, gotSecret)
	}

	resource := ghratelimit.Resource("core")
	rate := &ghratelimit.Rate{Remaining: 7, Reset: 11}
	tr.Limits.Notify(&http.Response{}, resource, rate)
	if got := testutil.ToFloat64(metrics.RateLimitRemaining.WithLabelValues("client-id", resource.String())); got != float64(rate.Remaining) {
		t.Fatalf("remaining gauge mismatch: got %v want %v", got, rate.Remaining)
	}
	if got := testutil.ToFloat64(metrics.RateLimitReset.WithLabelValues("client-id", resource.String())); got != float64(rate.Reset) {
		t.Fatalf("reset gauge mismatch: got %v want %v", got, rate.Reset)
	}
}

func TestConfigureGitHubApp(t *testing.T) {
	origApp := authApp
	defer func() { authApp = origApp }()

	metrics.RateLimitRemaining.Reset()
	metrics.RateLimitReset.Reset()

	base := &stubRoundTripper{}
	ts := &stubTokenSource{token: "app-token"}

	var gotApp, gotInstall, gotKey string
	authApp = func(ctx context.Context, appID, installationID, privateKey string) (oauth2.TokenSource, error) {
		gotApp, gotInstall, gotKey = appID, installationID, privateKey
		return ts, nil
	}

	balancing := configureGitHubApp(context.Background(), "app-1:inst-2:pk", base, nil)
	if len(balancing) != 1 {
		t.Fatalf("expected one transport, got %d", len(balancing))
	}

	tr := balancing[0]
	oauthTr, ok := tr.Base.(*oauth2.Transport)
	if !ok {
		t.Fatalf("expected oauth2.Transport base, got %T", tr.Base)
	}
	if oauthTr.Base != base {
		t.Fatalf("expected provided base transport to be used")
	}
	if oauthTr.Source != ts {
		t.Fatalf("unexpected token source")
	}
	if gotApp != "app-1" || gotInstall != "inst-2" || gotKey != "pk" {
		t.Fatalf("unexpected app params captured: %q/%q/%q", gotApp, gotInstall, gotKey)
	}

	resource := ghratelimit.Resource("core")
	rate := &ghratelimit.Rate{Remaining: 9, Reset: 13}
	tr.Limits.Notify(&http.Response{}, resource, rate)
	if got := testutil.ToFloat64(metrics.RateLimitRemaining.WithLabelValues("app-1:inst-2", resource.String())); got != float64(rate.Remaining) {
		t.Fatalf("remaining gauge mismatch: got %v want %v", got, rate.Remaining)
	}
	if got := testutil.ToFloat64(metrics.RateLimitReset.WithLabelValues("app-1:inst-2", resource.String())); got != float64(rate.Reset) {
		t.Fatalf("reset gauge mismatch: got %v want %v", got, rate.Reset)
	}
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.StdEncoding.EncodeToString(sum[:])
}
