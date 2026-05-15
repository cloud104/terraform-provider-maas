package maas

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTransport implements http.RoundTripper for tests.
type fakeTransport struct {
	calls atomic.Int32
	// responses is a list of (status, body, err) the transport will return
	// in order. Once exhausted, returns the last entry forever.
	steps []fakeStep
	// bodies records bytes seen by RoundTrip per call, for replay assertion.
	bodies [][]byte
}

type fakeStep struct {
	status int
	body   string
	err    error
}

func (f *fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	n := int(f.calls.Add(1)) - 1

	if req.Body != nil {
		b, _ := io.ReadAll(req.Body)
		f.bodies = append(f.bodies, b)

		_ = req.Body.Close()
	}

	idx := n
	if idx >= len(f.steps) {
		idx = len(f.steps) - 1
	}

	step := f.steps[idx]
	if step.err != nil {
		return nil, step.err
	}

	return &http.Response{
		StatusCode: step.status,
		Body:       io.NopCloser(strings.NewReader(step.body)),
		Header:     make(http.Header),
	}, nil
}

func newTestTransport(base http.RoundTripper) *retryingTransport {
	t := newRetryingTransport(base)
	t.baseDelay = time.Millisecond
	t.maxDelay = 5 * time.Millisecond

	return t
}

func TestRetryingTransport_RetriesECONNRESET(t *testing.T) {
	fake := &fakeTransport{steps: []fakeStep{
		{err: syscall.ECONNRESET},
		{status: 200, body: "ok"},
	}}
	tr := newTestTransport(fake)

	req, _ := http.NewRequest("GET", "http://example/", nil)

	resp, err := tr.RoundTrip(req)

	require.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, int32(2), fake.calls.Load())
}

func TestRetryingTransport_RetryBudgetExhausted(t *testing.T) {
	fake := &fakeTransport{steps: []fakeStep{
		{err: syscall.ECONNRESET},
	}}
	tr := newTestTransport(fake)

	req, _ := http.NewRequest("GET", "http://example/", nil)

	_, err := tr.RoundTrip(req)

	require.Error(t, err)
	assert.True(t, errors.Is(err, syscall.ECONNRESET))
	assert.Equal(t, int32(5), fake.calls.Load())
}

func TestRetryingTransport_NoRetryOn5xx(t *testing.T) {
	fake := &fakeTransport{steps: []fakeStep{
		{status: 502, body: "bad gateway"},
	}}
	tr := newTestTransport(fake)

	req, _ := http.NewRequest("POST", "http://example/", nil)

	resp, err := tr.RoundTrip(req)

	require.NoError(t, err)
	assert.Equal(t, 502, resp.StatusCode)
	assert.Equal(t, int32(1), fake.calls.Load(), "must not retry 5xx")
}

func TestRetryingTransport_PassesThroughContextCancel(t *testing.T) {
	fake := &fakeTransport{steps: []fakeStep{
		{err: context.Canceled},
	}}
	tr := newTestTransport(fake)

	req, _ := http.NewRequest("GET", "http://example/", nil)

	_, err := tr.RoundTrip(req)

	require.Error(t, err)
	assert.True(t, errors.Is(err, context.Canceled))
	assert.Equal(t, int32(1), fake.calls.Load(), "must not retry ctx cancel")
}

func TestRetryingTransport_BodyReplayedOnRetry(t *testing.T) {
	fake := &fakeTransport{steps: []fakeStep{
		{err: syscall.ECONNRESET},
		{status: 200, body: "ok"},
	}}
	tr := newTestTransport(fake)

	payload := "hello-world"
	req, _ := http.NewRequest("POST", "http://example/", bytes.NewReader([]byte(payload)))

	resp, err := tr.RoundTrip(req)

	require.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)
	require.Len(t, fake.bodies, 2)
	assert.Equal(t, payload, string(fake.bodies[0]))
	assert.Equal(t, payload, string(fake.bodies[1]), "body must be replayed exactly on retry")
}

func TestRetryingTransport_RespectsContextCancelBetweenAttempts(t *testing.T) {
	fake := &fakeTransport{steps: []fakeStep{
		{err: syscall.ECONNRESET},
	}}
	tr := newTestTransport(fake)
	tr.baseDelay = 50 * time.Millisecond
	tr.maxDelay = 1 * time.Second

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://example/", nil)

	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()

	_, err := tr.RoundTrip(req)

	require.Error(t, err)
	assert.True(t, errors.Is(err, context.Canceled))
	assert.LessOrEqual(t, fake.calls.Load(), int32(2), "should bail out during backoff")
}

func TestIsRetryableTransportError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"ctx canceled", context.Canceled, false},
		{"ctx deadline", context.DeadlineExceeded, false},
		{"io EOF", io.EOF, true},
		{"unexpected EOF", io.ErrUnexpectedEOF, true},
		{"ECONNRESET", syscall.ECONNRESET, true},
		{"ECONNREFUSED", syscall.ECONNREFUSED, true},
		{"unrelated error", errors.New("boom"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isRetryableTransportError(tc.err))
		})
	}
}
