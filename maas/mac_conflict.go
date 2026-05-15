package maas

import (
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/canonical/gomaasclient/client"
	"github.com/canonical/gomaasclient/entity"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/juju/gomaasapi/v2"
)

// findMachineByMAC returns the first MAAS machine whose interface set contains
// the given MAC address. MAAS supports server-side filtering via the
// `mac_address` query parameter on /machines/ — see
// gomaasclient/entity/node.go:39 (NodeGetParams.MACAddress).
//
// Returns (nil, nil) when no machine matches — the lookup is informational
// (used to recover from create-time idempotency gaps), not assertive.
func findMachineByMAC(c *client.Client, mac string) (*entity.Machine, error) {
	if mac == "" {
		return nil, nil
	}

	matches, err := c.Machines.Get(&entity.MachinesParams{MACAddress: []string{mac}})
	if err != nil {
		return nil, err
	}

	if len(matches) == 0 {
		return nil, nil
	}

	return &matches[0], nil
}

// isMACConflictError reports whether err is a MAAS 400 indicating the MAC
// address is already registered to another machine. Uses typed inspection of
// gomaasapi.ServerError rather than substring-matching err.Error().
func isMACConflictError(err error) bool {
	if err == nil {
		return false
	}

	se, ok := gomaasapi.GetServerError(err)
	if !ok {
		return false
	}

	if se.StatusCode != http.StatusBadRequest {
		return false
	}

	body := strings.ToLower(se.BodyMessage)
	if !strings.Contains(body, "mac") {
		return false
	}

	return strings.Contains(body, "already") || strings.Contains(body, "in use")
}

// adoptable reports whether m is in a status that we are willing to claim
// ownership of from a non-resolving prior create attempt, and is either
// unowned or owned by the same authed user this provider is running as.
//
// Refuses adoption of machines that are mid-deploy, deployed, or allocated to
// a different user — those represent foreign workloads and silent adoption
// would be a foot-gun.
func adoptable(m *entity.Machine, authedUser string) bool {
	switch m.StatusName {
	case "New", "Ready", "Failed commissioning", "Failed testing", "Commissioning":
		// adoptable states — fall through
	default:
		return false
	}

	return m.Owner == "" || m.Owner == authedUser
}

// createOrAdoptMachine encapsulates the idempotent-create flow:
//  1. Look up an existing machine by PXE MAC and adopt it if found in an
//     adoptable status — covers the "previous run created the machine but
//     dropped the response before Terraform persisted state" gap.
//  2. Otherwise call Machines.Create.
//  3. If Create fails with a MAC-conflict (race with another caller, or our
//     own retried POST), retry the lookup once and adopt if the result is
//     adoptable. Original error is surfaced on lookup miss.
//
// The "create" path is unchanged for callers without a PXE MAC (e.g. IPMI
// power_type without MAC supplied) — query-first is skipped, plain Create
// is used, no MAC-conflict recovery is possible.
func createOrAdoptMachine(d *schema.ResourceData, cfg *ClientConfig, powerParams map[string]any) (*entity.Machine, error) {
	c := cfg.Client
	mac, _ := d.Get("pxe_mac_address").(string)

	if mac != "" {
		if adopted, err := adoptByMAC(c, mac, cfg.AuthedUsername); err != nil {
			log.Printf("[WARN] pre-create lookup by MAC %s failed (continuing to Create): %v", mac, err)
		} else if adopted != nil {
			log.Printf("[INFO] adopting pre-existing machine %s by MAC %s", adopted.SystemID, mac)
			return adopted, nil
		}
	}

	machine, err := c.Machines.Create(getMachineCreateParams(d), powerParams)
	if err == nil {
		return machine, nil
	}

	if mac == "" || !isMACConflictError(err) {
		return nil, err
	}

	// Race window: another caller (or our own retried POST) won — try lookup
	// once more before surfacing the conflict.
	adopted, lookupErr := adoptByMAC(c, mac, cfg.AuthedUsername)
	if lookupErr != nil || adopted == nil {
		return nil, err
	}

	log.Printf("[INFO] adopting machine %s after MAC conflict on Create", adopted.SystemID)

	return adopted, nil
}

// adoptByMAC looks up a machine by MAC and returns it only when its current
// status + owner make adoption safe; otherwise returns (nil, nil).
func adoptByMAC(c *client.Client, mac, authedUser string) (*entity.Machine, error) {
	m, err := findMachineByMAC(c, mac)
	if err != nil || m == nil {
		return nil, err
	}

	if !adoptable(m, authedUser) {
		log.Printf("[INFO] machine %s matches MAC %s but is not adoptable (status=%s, owner=%q)", m.SystemID, mac, m.StatusName, m.Owner)
		return nil, nil
	}

	return m, nil
}

// resolveAuthedUser returns the username of the API key that built c.
// Calls /MAAS/api/2.0/users/?op=whoami once; callers should cache the result
// on ClientConfig so per-resource Create paths don't pay this round trip.
func resolveAuthedUser(c *client.Client) (string, error) {
	u, err := c.Users.Whoami()
	if err != nil {
		return "", fmt.Errorf("whoami: %w", err)
	}

	return u.UserName, nil
}
