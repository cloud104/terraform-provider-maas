package maas

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSplitMachineTagID(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		sysID   string
		tagName string
		wantErr bool
	}{
		{"happy path", "abc123/virtual", "abc123", "virtual", false},
		{"tag with hyphens", "node-42/pool-cp-02e21f07-1", "node-42", "pool-cp-02e21f07-1", false},
		{"empty", "", "", "", true},
		{"missing tag", "abc123/", "", "", true},
		{"missing sysid", "/virtual", "", "", true},
		{"no slash", "abc123virtual", "", "", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sysID, tagName, err := splitMachineTagID(tc.in)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}

			assert.NoError(t, err)
			assert.Equal(t, tc.sysID, sysID)
			assert.Equal(t, tc.tagName, tagName)
		})
	}
}

func TestJoinMachineTagID(t *testing.T) {
	assert.Equal(t, "abc123/virtual", joinMachineTagID("abc123", "virtual"))
	assert.Equal(t, "node-42/pool-cp-02e21f07-1", joinMachineTagID("node-42", "pool-cp-02e21f07-1"))
}

func TestSplitJoinRoundTrip(t *testing.T) {
	id := joinMachineTagID("xyz789", "tag-with-dashes")

	sysID, tagName, err := splitMachineTagID(id)
	assert.NoError(t, err)
	assert.Equal(t, "xyz789", sysID)
	assert.Equal(t, "tag-with-dashes", tagName)
}
