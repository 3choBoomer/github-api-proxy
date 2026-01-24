package proxy

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/gofri/go-github-ratelimit/v2/github_ratelimit/github_primary_ratelimit"
	"github.com/rs/zerolog/log"
)

// NewReverseProxy builds a reverse proxy wired with rewrite, response modification,
// provided transport, and a rate-limit aware error handler.
func NewReverseProxy(proxyURL *url.URL, transport http.RoundTripper) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(proxyURL)
			pr.SetXForwarded()
		},
		ModifyResponse: func(resp *http.Response) error {
			if link := resp.Header.Get("Link"); link != "" {
				resp.Header.Set("Link", strings.ReplaceAll(
					link,
					proxyURL.String(),
					resp.Request.Header.Get("X-Forwarded-Proto")+"://"+resp.Request.Header.Get("X-Forwarded-Host")+"/",
				))
			}
			return nil
		},
		Transport:    transport,
		ErrorHandler: handleProxyError,
	}
}

func handleProxyError(w http.ResponseWriter, r *http.Request, err error) {
	var limitReached *github_primary_ratelimit.RateLimitReachedError
	if errors.As(err, &limitReached) {
		if limitReached != nil && limitReached.Response != nil {
			for k, v := range limitReached.Response.Header {
				for _, s := range v {
					w.Header().Add(k, s)
				}
			}
			w.WriteHeader(limitReached.Response.StatusCode)
			_, _ = io.Copy(w, limitReached.Response.Body)
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}

	log.Error().Err(err).Str("url", r.URL.String()).Msg("proxy error")
	w.WriteHeader(http.StatusBadGateway)
	errStruct := struct {
		Error        string `json:"error"`
		RequestedUrl string `json:"requested_url"`
	}{
		Error:        err.Error(),
		RequestedUrl: r.URL.String(),
	}
	b, _ := json.Marshal(errStruct)
	_, _ = w.Write(b)
}
