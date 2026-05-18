package maas

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"math/rand"
	"net"
	"net/http"
	"syscall"
	"time"
)

// retryingTransport wraps an http.RoundTripper and retries only on
// transport-level errors where we are confident the request never reached
// application code on the server (connection reset, EOF, i/o timeout, TLS
// handshake timeout).
//
// It deliberately does NOT retry on 5xx responses: the MAAS server may have
// already accepted and processed the request before returning 5xx, and
// retrying a POST in that state would create duplicates. The MAC-conflict
// recovery path (mac_conflict.go) handles the duplicate-create case that
// arises when 5xx-or-similar truncations slip through.
type retryingTransport struct {
	base        http.RoundTripper
	maxAttempts int
	baseDelay   time.Duration
	maxDelay    time.Duration
	rnd         *rand.Rand
}

func newRetryingTransport(base http.RoundTripper) *retryingTransport {
	if base == nil {
		base = http.DefaultTransport
	}

	return &retryingTransport{
		base:        base,
		maxAttempts: 5,
		baseDelay:   1 * time.Second,
		maxDelay:    30 * time.Second,
		rnd:         rand.New(rand.NewSource(time.Now().UnixNano())),
	}
}

func (t *retryingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Buffer the body once so we can replay it on retries. gomaasapi already
	// buffers POST bodies internally, but a future caller could pass an
	// io.Reader-backed body; buffering here is cheap insurance.
	var bodyBytes []byte

	if req.Body != nil {
		b, err := io.ReadAll(req.Body)
		_ = req.Body.Close()

		if err != nil {
			return nil, err
		}

		bodyBytes = b
	}

	var (
		resp    *http.Response
		lastErr error
	)

	for attempt := 0; attempt < t.maxAttempts; attempt++ {
		if bodyBytes != nil {
			req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		}

		resp, lastErr = t.base.RoundTrip(req)
		if lastErr == nil {
			return resp, nil
		}

		if !isRetryableTransportError(lastErr) {
			return resp, lastErr
		}

		if attempt == t.maxAttempts-1 {
			break
		}

		delay := t.backoff(attempt)
		log.Printf("[DEBUG] retrying transport error (attempt %d/%d after %s): %v", attempt+1, t.maxAttempts, delay, lastErr)

		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(delay):
		}
	}

	return resp, lastErr
}

// backoff returns the wait duration before attempt `attempt+1`.
// Exponential: baseDelay * 2^attempt, capped at maxDelay, with ±20% jitter.
func (t *retryingTransport) backoff(attempt int) time.Duration {
	d := t.baseDelay << attempt
	if d <= 0 || d > t.maxDelay {
		d = t.maxDelay
	}

	jitter := 0.8 + 0.4*t.rnd.Float64()

	return time.Duration(float64(d) * jitter)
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
