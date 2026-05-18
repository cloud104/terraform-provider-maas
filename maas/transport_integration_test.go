package maas

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/canonical/gomaasclient/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTransportIntegration_RetryThroughGomaasapi exercises the full stack:
// retryingTransport wraps the default RoundTripper, which is what
// gomaasapi's authenticated client uses. We point it at an httptest server
// that hangs up mid-response on the first request, then returns 200. The
// client-side error appears as either io.EOF / io.ErrUnexpectedEOF /
// "connection reset by peer" depending on timing — all retryable. The
// retried request must succeed and the caller must see a normal response.
//
// Why this matters: per-call retry helpers (e.g. canonical PR #459's
// retryOnTransient) cover only the explicit poll loops. Our transport
// retry covers EVERY API call gomaasclient makes — including the
// non-obvious ones (Tag.GetMachines, Users.Whoami, etc.).
func TestTransportIntegration_RetryThroughGomaasapi(t *testing.T) {
	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			// Hijack the connection and slam it shut without writing a
			// response → client sees a transport-level error before any
			// HTTP status line is read.
			hj, ok := w.(http.Hijacker)
			require.True(t, ok, "ResponseWriter must support hijacking")

			conn, _, err := hj.Hijack()
			require.NoError(t, err)

			_ = conn.Close()

			return
		}

		// Second attempt: well-formed JSON the gomaasapi MAASObject parser accepts.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"resource_uri":"/MAAS/api/2.0/version/","version":"3.5.0"}`))
	}))
	defer srv.Close()

	// Build the real gomaasclient stack against our flapping server.
	// API key format is "consumer:token:secret"; values don't matter — the
	// server doesn't verify OAuth signatures.
	c, err := client.GetClientWithTransport(srv.URL+"/MAAS/api/", "ck:tk:tks", "2.0", newRetryingTransport(http.DefaultTransport))
	require.NoError(t, err)

	// Version.Get is the simplest GET; the server returns the same body
	// on every successful request. Both calls land on the same handler;
	// the first one trips the hijack-close, the second succeeds.
	v, err := c.Version.Get()
	require.NoError(t, err)
	assert.Equal(t, "3.5.0", v.Version)
	assert.Equal(t, int32(2), calls.Load(), "expected exactly one retry")
}

// TestTransportIntegration_NoRetryOn5xx verifies that a 5xx status is
// surfaced to the caller without retry — protects against accidentally
// retrying POSTs that the server already processed.
func TestTransportIntegration_NoRetryOn5xx(t *testing.T) {
	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`upstream borked`))
	}))
	defer srv.Close()

	c, err := client.GetClientWithTransport(srv.URL+"/MAAS/api/", "ck:tk:tks", "2.0", newRetryingTransport(http.DefaultTransport))
	require.NoError(t, err)

	_, err = c.Version.Get()
	require.Error(t, err, "5xx must surface to caller")
	assert.Equal(t, int32(1), calls.Load(), "5xx must not retry")
}
