package transport

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bored-engineer/github-api-proxy/metrics"
	ghauth "github.com/bored-engineer/github-auth-http-transport"
	ghtransport "github.com/bored-engineer/github-conditional-http-transport"
	ghratelimit "github.com/bored-engineer/github-rate-limit-http-transport"
	"github.com/bored-engineer/ratelimit-transport"
	ghRateLimitManager "github.com/gofri/go-github-ratelimit/v2/github_ratelimit"
	"github.com/gofri/go-github-ratelimit/v2/github_ratelimit/github_primary_ratelimit"
	"github.com/gofri/go-github-ratelimit/v2/github_ratelimit/github_secondary_ratelimit"
	"github.com/rs/zerolog/log"
	"golang.org/x/oauth2"
)

// AuthBasic is overridable for tests.
var authBasic = func(base http.RoundTripper, clientID, clientSecret string) (http.RoundTripper, error) {
	return ghauth.Basic(base, clientID, clientSecret)
}

// AuthApp is overridable for tests.
var authApp = func(ctx context.Context, appID, installationID, privateKey string) (oauth2.TokenSource, error) {
	return ghauth.App(ctx, appID, installationID, privateKey)
}

// Config bundles transport setup inputs.
type Config struct {
	LogAllRequests            bool
	LoggingWrapper            func(base http.RoundTripper) http.RoundTripper
	Storage                   ghtransport.Storage
	AuthOAuth                 []string
	AuthApp                   []string
	AuthToken                 []string
	RateInterval              time.Duration
	ProxyURL                  *url.URL
	EnableRateLimitMiddleware bool
	RPH                       int
	Background                func(label string, fn func() error)
}

// SetupTransport wires caching, auth balancing, optional logging, rate limiting, and middleware.
func SetupTransport(ctx context.Context, cfg Config) http.RoundTripper {
	bg := cfg.Background
	if bg == nil {
		bg = func(label string, fn func() error) {
			go func() {
				defer func() {
					if r := recover(); r != nil {
						log.Fatal().Str("component", label).Interface("panic", r).Msg("background panic")
					}
				}()
				if err := fn(); err != nil {
					log.Fatal().Str("component", label).Err(err).Msg("background task failed")
				}
			}()
		}
	}

	var transport http.RoundTripper = http.DefaultTransport
	if cfg.LogAllRequests && cfg.LoggingWrapper != nil {
		transport = cfg.LoggingWrapper(transport)
		log.Debug().Msg("enabled request logging transport")
	}

	transport = ghtransport.NewTransport(cfg.Storage, transport)
	log.Debug().Msg("configured caching transport")

	if len(cfg.AuthOAuth) > 0 || len(cfg.AuthApp) > 0 || len(cfg.AuthToken) > 0 {
		log.Debug().Ints("counts", []int{len(cfg.AuthOAuth), len(cfg.AuthApp), len(cfg.AuthToken)}).Msg("configuring authenticated transports")

		var authTransports []*ghratelimit.Transport

		for _, params := range cfg.AuthOAuth {
			authTransports = configureOAuthTransport(params, transport, authTransports)
		}
		for _, appParams := range cfg.AuthApp {
			authTransports = configureGitHubApp(ctx, appParams, transport, authTransports)
		}
		for _, token := range cfg.AuthToken {
			authTransports = configurePATTransport(token, transport, authTransports)
		}

		balancing := ghratelimit.NewBalancingTransport(authTransports,
			ghratelimit.WithStrategy(ghratelimit.StrategyResetTimeInPastAndMostRemaining))
		log.Debug().Int("auth_transports", len(authTransports)).Msg("balancing authenticated transports")

		bg("rate-limit-poll", func() error {
			balancing.Poll(ctx, cfg.RateInterval, cfg.ProxyURL.ResolveReference(&url.URL{Path: "/rate_limit"}))
			return nil
		})

		transport = balancing

		if cfg.EnableRateLimitMiddleware {
			transport = ghRateLimitManager.New(transport,
				github_primary_ratelimit.WithLimitDetectedCallback(onPrimaryRateLimitDetected),
				github_primary_ratelimit.WithLimitResetCallback(onPrimaryRateLimitReset),
				github_secondary_ratelimit.WithLimitDetectedCallback(onSecondaryRateLimitDetected))
		}
	} else {
		if cfg.RPH > 0 {
			transport = ratelimit.New(transport, cfg.RPH, ratelimit.Per(time.Hour))
			log.Debug().Int("rph", cfg.RPH).Msg("configured RPH transport")
		}
	}

	return transport
}

// ConfigureGitHubApp wires GitHub App auth into rate-limit aware transport slice.
func configureGitHubApp(ctx context.Context, appParams string, base http.RoundTripper, transports []*ghratelimit.Transport) []*ghratelimit.Transport {
	appID, appParams, ok := strings.Cut(appParams, ":")
	if !ok {
		log.Fatal().Str("params", appParams).Msg("invalid GitHub App")
	}
	installationID, privateKey, ok := strings.Cut(appParams, ":")
	if !ok {
		log.Fatal().Str("params", appParams).Msg("invalid GitHub App")
	}
	ts, err := authApp(ctx, appID, installationID, privateKey)
	if err != nil {
		log.Fatal().Err(err).Str("app_id", appID).Msg("ghauth.App failed")
	}
	transports = append(transports, &ghratelimit.Transport{
		Base: &oauth2.Transport{Base: base, Source: ts},
		Limits: ghratelimit.Limits{
			Notify: func(resp *http.Response, resource ghratelimit.Resource, rate *ghratelimit.Rate) {
				metrics.RateLimitRemaining.WithLabelValues(appID+":"+installationID, resource.String()).Set(float64(rate.Remaining))
				metrics.RateLimitReset.WithLabelValues(appID+":"+installationID, resource.String()).Set(float64(rate.Reset))
			},
		},
	})
	return transports
}

// ConfigureOAuthTransport wires OAuth client auth into rate-limit aware transport slice.
func configureOAuthTransport(params string, base http.RoundTripper, transports []*ghratelimit.Transport) []*ghratelimit.Transport {
	clientID, clientSecret, ok := strings.Cut(params, ":")
	if !ok {
		log.Fatal().Str("params", params).Msg("invalid OAuth client")
	}
	authTransport, err := authBasic(base, clientID, clientSecret)
	if err != nil {
		log.Fatal().Err(err).Str("client_id", clientID).Msg("ghauth.Basic failed")
	}
	transports = append(transports, &ghratelimit.Transport{
		Base: authTransport,
		Limits: ghratelimit.Limits{
			Notify: func(resp *http.Response, resource ghratelimit.Resource, rate *ghratelimit.Rate) {
				metrics.RateLimitRemaining.WithLabelValues(clientID, resource.String()).Set(float64(rate.Remaining))
				metrics.RateLimitReset.WithLabelValues(clientID, resource.String()).Set(float64(rate.Reset))
			},
		},
	})
	return transports
}

// ConfigurePATTransport wires PAT auth into rate-limit aware transport slice.
func configurePATTransport(token string, base http.RoundTripper, transports []*ghratelimit.Transport) []*ghratelimit.Transport {
	tokenID, token, ok := strings.Cut(token, ":")
	if !ok {
		token = tokenID
		hashed := sha256.Sum256([]byte(token))
		tokenID = base64.StdEncoding.EncodeToString(hashed[:])
	}
	transports = append(transports, &ghratelimit.Transport{
		Base: &oauth2.Transport{Base: base, Source: oauth2.StaticTokenSource(ghauth.Token(token))},
		Limits: ghratelimit.Limits{
			Notify: func(resp *http.Response, resource ghratelimit.Resource, rate *ghratelimit.Rate) {
				metrics.RateLimitRemaining.WithLabelValues(tokenID, resource.String()).Set(float64(rate.Remaining))
				metrics.RateLimitReset.WithLabelValues(tokenID, resource.String()).Set(float64(rate.Reset))
			},
		},
	})
	return transports
}

func onSecondaryRateLimitDetected(_ *github_secondary_ratelimit.CallbackContext) {
	metrics.AbuseRateLimitTriggered.WithLabelValues().Inc()
}

func onPrimaryRateLimitReset(ctx *github_primary_ratelimit.CallbackContext) {
	metrics.AllTransportsExhausted.WithLabelValues(string(ctx.Category)).Set(0)
}

func onPrimaryRateLimitDetected(ctx *github_primary_ratelimit.CallbackContext) {
	metrics.AllTransportsExhausted.WithLabelValues(string(ctx.Category)).Set(1)
}
