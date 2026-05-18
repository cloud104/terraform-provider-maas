package maas

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"syscall"
	"time"

	"github.com/hashicorp/go-retryablehttp"
)

const (
	retryMaxAttempts = 4 // 1 initial + 4 retries = 5 total
	retryWaitMin     = 1 * time.Second
	retryWaitMax     = 30 * time.Second
)

// newRetryingTransport returns an http.RoundTripper that wraps base with
// retry-on-transport-error semantics, delegating to hashicorp/go-retryablehttp
// for body replay, exponential backoff, and jitter.
//
// Retry policy (see checkRetryTransportOnly) intentionally diverges from
// retryablehttp.DefaultRetryPolicy:
//   - never retries on 5xx responses (the MAAS server may have already
//     processed the request before returning 5xx; replaying a POST would
//     create duplicates — the MAC-conflict recovery path in mac_conflict.go
//     handles the duplicate-create case)
//   - never retries on context.Canceled / context.DeadlineExceeded
func newRetryingTransport(base http.RoundTripper) http.RoundTripper {
	return newRetryingTransportWithOpts(base, retryMaxAttempts, retryWaitMin, retryWaitMax)
}

// newRetryingTransportWithOpts is the test seam — production code uses
// newRetryingTransport with the package defaults.
func newRetryingTransportWithOpts(base http.RoundTripper, maxRetries int, waitMin, waitMax time.Duration) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}

	rc := retryablehttp.NewClient()
	rc.HTTPClient.Transport = base
	rc.RetryMax = maxRetries
	rc.RetryWaitMin = waitMin
	rc.RetryWaitMax = waitMax
	rc.Logger = nil // gomaasapi already logs; avoid duplicate noise
	rc.CheckRetry = checkRetryTransportOnly
	rc.Backoff = retryablehttp.DefaultBackoff

	return rc.StandardClient().Transport
}

// checkRetryTransportOnly retries only on transport-level errors where we are
// confident the request never reached application code on the server.
func checkRetryTransportOnly(ctx context.Context, resp *http.Response, err error) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}

	if err == nil {
		// resp present: never retry based on status code (5xx hazard).
		return false, nil
	}

	if isRetryableTransportError(err) {
		return true, nil
	}

	return false, err
}

// isRetryableTransportError reports whether err is a transport-level error
// safe to retry — connection reset, EOF, i/o timeout, TLS handshake timeout.
// It deliberately rejects caller-driven context cancellation.
func isRetryableTransportError(err error) bool {
	if err == nil {
		return false
	}

	// Never retry caller-driven cancellation/deadline.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}

	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}

	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}

	// *net.OpError without Timeout() set — covers "broken pipe", DNS lookup
	// transient failures, etc.
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}

	return false
}
