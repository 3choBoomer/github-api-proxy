package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	RateLimitRemaining      *prometheus.GaugeVec
	RateLimitReset          *prometheus.GaugeVec
	AllTransportsExhausted  *prometheus.GaugeVec
	AbuseRateLimitTriggered *prometheus.CounterVec
	Latency                 *prometheus.SummaryVec
)

type MetricsConfig struct {
	Namespace                   string
	Subsystem                   string
	RemainingName               string
	ResetName                   string
	TransportsExhaustedName     string
	AbuseRateLimitTriggeredName string
	LatencyName                 string
}

func SetUpPrometheusMetrics(cfg MetricsConfig) {
	RateLimitRemaining = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: cfg.Namespace,
			Name:      cfg.RemainingName,
			Help:      "Number of requests remaining in the current rate limit window",
			Subsystem: cfg.Subsystem,
		},
		[]string{"client_id", "resource"},
	)

	RateLimitReset = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: cfg.Namespace,
			Name:      cfg.ResetName,
			Help:      "Unix timestamp when the current rate limit window resets",
			Subsystem: cfg.Subsystem,
		},
		[]string{"client_id", "resource"},
	)

	AllTransportsExhausted = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: cfg.Namespace,
			Name:      cfg.TransportsExhaustedName,
			Help:      "Indicates whether all transports are currently exhausted (1 for true, 0 for false)",
		},
		[]string{"resource"},
	)

	AbuseRateLimitTriggered = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: cfg.Namespace,
			Name:      cfg.AbuseRateLimitTriggeredName,
			Help:      "Counts the number of times an abuse rate limit has been triggered",
			Subsystem: cfg.Subsystem,
		},
		[]string{"resource"},
	)

	Latency = promauto.NewSummaryVec(prometheus.SummaryOpts{
		Namespace: cfg.Namespace,
		Subsystem: cfg.Subsystem,
		Name:      cfg.LatencyName,
		Help:      "The latency of the GitHub API",
		Objectives: map[float64]float64{
			0.50: 0.050,
			0.75: 0.025,
			0.90: 0.010,
			0.95: 0.005,
			0.99: 0.001,
		},
	}, []string{"status"})
}
