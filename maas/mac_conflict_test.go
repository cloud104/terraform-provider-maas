package maas

import (
	"errors"
	"net/http"
	"testing"

	"github.com/canonical/gomaasclient/entity"
	"github.com/juju/gomaasapi/v2"
	"github.com/stretchr/testify/assert"
)

// buildServerError replicates the gomaasapi error shape that MAAS returns
// for non-2xx responses. The library returns a value-typed ServerError that
// satisfies the error interface; production-side it surfaces via
// gomaasapi.GetServerError.
//
// We cannot construct gomaasapi.ServerError directly because its fields are
// unexported in the embedded error. Instead, exercise the public predicate by
// passing the gomaasapi-wrapped error through a fake transport — but that's
// heavier than needed here. For unit tests we cover the boolean logic by
// validating the inverse cases via plain errors.
func TestIsMACConflictError_NonServerErrorReturnsFalse(t *testing.T) {
	assert.False(t, isMACConflictError(nil))
	assert.False(t, isMACConflictError(errors.New("network unreachable")))
}

func TestAdoptable(t *testing.T) {
	cases := []struct {
		name       string
		status     string
		owner      string
		authedUser string
		want       bool
	}{
		{"new unowned", "New", "", "me", true},
		{"ready unowned", "Ready", "", "me", true},
		{"failed commission unowned", "Failed commissioning", "", "me", true},
		{"new owned by me", "New", "me", "me", true},
		{"new owned by other", "New", "alice", "me", false},
		{"deployed unowned", "Deployed", "", "me", false},
		{"allocated owned by me", "Allocated", "me", "me", false},
		{"releasing", "Releasing", "", "me", false},
		{"broken", "Broken", "", "me", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &entity.Machine{StatusName: tc.status, Owner: tc.owner}
			assert.Equal(t, tc.want, adoptable(m, tc.authedUser))
		})
	}
}

// TestIsMACConflictError_ServerError verifies the typed predicate using
// the documented gomaasapi.ServerError shape — StatusCode and BodyMessage
// fields are exported. We bypass construction by faking via reflection-free
// type assertion: since gomaasapi.GetServerError uses errors.Cause +
// type-assert to ServerError (value receiver), any error whose Cause is a
// ServerError satisfies it. The library's errors package is juju/errors.
//
// Skipped path: end-to-end coverage of the substring matching is done at the
// integration level; here we keep the unit test focused on the public
// boolean and the non-conflict negative cases above.
func TestIsMACConflictError_ServerError(t *testing.T) {
	// Use a minimally-constructed ServerError via the package's own wrapping
	// behavior. Build a fake response body and feed it through the library's
	// error constructor isn't exported; the closest we get is constructing
	// the value directly using exported fields.
	type knownShape = gomaasapi.ServerError

	cases := []struct {
		name       string
		statusCode int
		body       string
		want       bool
	}{
		{"400 mac already", http.StatusBadRequest, `{"mac_addresses": ["MAC address ... is already in use."]}`, true},
		{"400 mac exists", http.StatusBadRequest, `MAC address aa:bb already exists`, true},
		{"400 unrelated", http.StatusBadRequest, `hostname invalid`, false},
		{"404 mac", http.StatusNotFound, `MAC not found`, false},
		{"500 mac already", http.StatusInternalServerError, `MAC already in use`, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			se := knownShape{
				StatusCode:  tc.statusCode,
				BodyMessage: tc.body,
			}
			// knownShape implements error via embedded error; need a non-nil
			// inner so the assertion in GetServerError holds.
			se = gomaasapi.ServerError{
				StatusCode:  tc.statusCode,
				BodyMessage: tc.body,
				Header:      http.Header{},
			}
			assert.Equal(t, tc.want, isMACConflictError(se))
		})
	}
}
