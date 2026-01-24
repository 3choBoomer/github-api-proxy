package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"time"

	"github.com/bored-engineer/github-api-proxy/cache"
	"github.com/bored-engineer/github-api-proxy/metrics"
	proxysetup "github.com/bored-engineer/github-api-proxy/proxy"
	"github.com/bored-engineer/github-api-proxy/transport"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/pflag"
)

func runBackground(label string, fn func() error) {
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

func main() {
	// Initialize zerolog
	zerolog.TimeFieldFormat = time.RFC3339Nano

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	apiURL := pflag.String("url", "https://api.github.com/", "GitHub API URL")
	listenAddr := pflag.String("listen", "127.0.0.1:44879", "Address to listen on")
	tlsCert := pflag.String("tls-cert", "", "TLS certificate file to use")
	tlsKey := pflag.String("tls-key", "", "TLS key file to use")
	pebbleDBPath := pflag.String("pebble-db", "", "Path to PebbleDB to use for caching")
	boltDBPath := pflag.String("bbolt-db", "", "Path to BoltDB to use for caching")
	boltDBBucket := pflag.String("bbolt-bucket", "github-api-proxy", "BoltDB bucket to use for caching")
	s3Bucket := pflag.String("s3-bucket", "", "S3 bucket to use")
	s3Region := pflag.String("s3-region", "", "S3 region to use")
	s3Endpoint := pflag.String("s3-endpoint", "", "S3 endpoint to use")
	s3Prefix := pflag.String("s3-prefix", "", "S3 prefix to use")
	redisAddr := pflag.String("redis-addr", "", "Redis address to use")
	redisPort := pflag.String("redis-port", "6379", "Redis port to use")
	redisUsername := pflag.String("redis-username", "", "Redis username to use")
	redisPassword := pflag.String("redis-password", "", "Redis password to use")
	redisDB := pflag.Int("redis-db", 0, "Redis database to use")
	authOAuth := pflag.StringSlice("auth-oauth", nil, "OAuth clients for GitHub API authentication in the format 'client_id:client_secret'")
	authApp := pflag.StringSlice("auth-app", nil, "GitHub App clients for GitHub API authentication in the format 'app_id:installation_id:private_key'")
	authToken := pflag.StringSlice("auth-token", nil, "GitHub personal access tokens for GitHub API authentication with an optional identifier for use in metrics labeling in the format 'token' or 'identifier:token'")
	rph := pflag.Int("rph", 0, "maximum requests per hour (per authentication token)")
	enableRateLimitMiddleware := pflag.Bool("enable-rl-middleware", false, "Enable rate-limit transport to wait on secondary rate limits and emit errors on primary rate limit exceeded. Also publishes Prometheus metrics on both.")
	metricRemainingName := pflag.String("metric-remaining-name", "rate_limit_remaining", "Prometheus metric name for remaining requests gauge")
	metricSubsystem := pflag.String("metric-subsystem", "github", "Prometheus subsystem for metrics")
	metricNamespace := pflag.String("metric-namespace", "", "Prometheus namespace for metrics")
	metricResetName := pflag.String("rate-limit-reset-name", "rate_limit_reset", "Prometheus metric name for reset timestamp gauge")
	metricTransportsExhaustedName := pflag.String("metric-transports-exhausted-name", "all_transports_exhausted", "Prometheus metric name for all transports exhausted gauge")
	metricAbuseRateLimitTriggeredName := pflag.String("metric-abuse-rate-limit-triggered-name", "abuse_rate_limit_triggered", "Prometheus metric name for abuse rate limit triggered counter")
	metricLatencyName := pflag.String("metric-latency-name", "latency_seconds", "Prometheus metric name for request latency summary")
	rateInterval := pflag.Duration("rate-interval", 60*time.Second, "Interval for rate limit checks")
	logAllRequests := pflag.Bool("log-all-requests", false, "Log all requests to the GitHub API")
	pflag.Parse()

	log.Debug().Msg("parsed CLI flags")

	proxyURL, err := url.Parse(*apiURL)
	if err != nil {
		log.Fatal().Err(err).Msg("url.Parse failed")
	}
	log.Debug().Str("api_url", proxyURL.String()).Msg("parsed proxy URL")

	metrics.SetUpPrometheusMetrics(metrics.MetricsConfig{
		Namespace:                   *metricNamespace,
		Subsystem:                   *metricSubsystem,
		RemainingName:               *metricRemainingName,
		ResetName:                   *metricResetName,
		TransportsExhaustedName:     *metricTransportsExhaustedName,
		AbuseRateLimitTriggeredName: *metricAbuseRateLimitTriggeredName,
		LatencyName:                 *metricLatencyName,
	})
	log.Debug().Msg("configured Prometheus metrics")

	storage, storageClose := cache.SetUpStorage(ctx, cache.Config{
		PebbleDBPath:  *pebbleDBPath,
		BoltDBPath:    *boltDBPath,
		BoltDBBucket:  *boltDBBucket,
		S3Bucket:      *s3Bucket,
		S3Region:      *s3Region,
		S3Endpoint:    *s3Endpoint,
		S3Prefix:      *s3Prefix,
		RedisAddr:     *redisAddr,
		RedisPort:     *redisPort,
		RedisUsername: *redisUsername,
		RedisPassword: *redisPassword,
		RedisDB:       *redisDB,
	})
	if storageClose != nil {
		defer storageClose()
	}

	rt := transport.SetupTransport(ctx, transport.Config{
		LogAllRequests:            *logAllRequests,
		LoggingWrapper:            func(base http.RoundTripper) http.RoundTripper { return &transport.LoggingTransport{Base: base} },
		Storage:                   storage,
		AuthOAuth:                 *authOAuth,
		AuthApp:                   *authApp,
		AuthToken:                 *authToken,
		RateInterval:              *rateInterval,
		ProxyURL:                  proxyURL,
		EnableRateLimitMiddleware: *enableRateLimitMiddleware,
		RPH:                       *rph,
		Background:                runBackground,
	})

	proxy := proxysetup.NewReverseProxy(proxyURL, rt)
	log.Debug().Msg("configured reverse proxy")

	// Set up the HTTP router.
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte(`{"status":"healthy"}`))
	})
	mux.Handle("/", proxy)
	mux.Handle("/metrics", promhttp.Handler())
	mux.Handle("/api/v3/", http.StripPrefix("/api/v3/", proxy))
	log.Debug().Msg("router ready")

	// Start the HTTP server.
	server := &http.Server{
		Addr:    *listenAddr,
		Handler: mux,
	}
	log.Debug().Str("listen_addr", *listenAddr).Msg("starting HTTP server")

	runBackground("http-server", func() error {
		if *tlsCert != "" && *tlsKey != "" {
			if err := server.ListenAndServeTLS(*tlsCert, *tlsKey); !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		}
		if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	})
	log.Debug().Msg("server goroutine launched")

	// When an interrupt is received, gracefully shut down the HTTP server.
	<-ctx.Done()
	log.Debug().Msg("shutting down HTTP server")
	if err := server.Shutdown(ctx); err != nil {
		log.Fatal().Err(err).Msg("(*http.Server).Shutdown failed")
		time.Sleep(2 * time.Second)
	}

}
