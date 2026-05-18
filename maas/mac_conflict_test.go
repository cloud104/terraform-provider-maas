package maas

import (
	"testing"

	"github.com/canonical/gomaasclient/entity"
	"github.com/stretchr/testify/assert"
)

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

