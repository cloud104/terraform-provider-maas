package maas_test

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"terraform-provider-maas/maas"
	"terraform-provider-maas/maas/testutils"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// TestAccResourceMAASMachineTag_basic exercises Create / Read / Import /
// Delete of the maas_machine_tag association resource against a real MAAS.
// Requires TF_ACC_MACHINE_HOSTNAME (an existing machine) + TF_ACC=1 +
// MAAS_API_URL/KEY/VERSION.
func TestAccResourceMAASMachineTag_basic(t *testing.T) {
	hostname := os.Getenv("TF_ACC_MACHINE_HOSTNAME")
	tagName := acctest.RandomWithPrefix("tf-mt")

	resource.Test(t, resource.TestCase{
		PreCheck:     func() { testutils.PreCheck(t, []string{"TF_ACC_MACHINE_HOSTNAME"}) },
		Providers:    testutils.TestAccProviders,
		CheckDestroy: testAccCheckMAASMachineTagDestroy,
		ErrorCheck:   func(err error) error { return err },
		Steps: []resource.TestStep{
			{
				Config: testAccMAASMachineTag(hostname, tagName),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckMAASMachineTagAttached(hostname, tagName),
					resource.TestCheckResourceAttr("maas_machine_tag.test", "tag", tagName),
				),
			},
			{
				ResourceName:      "maas_machine_tag.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccResourceMAASMachineTag_NoFlapMultiCaller is the regression test
// for the original tsmgmt01 tag-flap bug. Two maas_machine_tag rows
// attach two different machines to the SAME shared tag. After apply,
// BOTH machines must still be attached — i.e. no row-replacement of
// the shared tag's membership list.
//
// With maas_tag.machines this fails because each caller's Update calls
// AddMachines(its-id) + RemoveMachines(everything-else), wiping the
// other caller's row. With maas_machine_tag each row is independent.
//
// Requires TF_ACC_MACHINE_HOSTNAME and TF_ACC_MACHINE_HOSTNAME_2 — two
// existing distinct machines.
func TestAccResourceMAASMachineTag_NoFlapMultiCaller(t *testing.T) {
	host1 := os.Getenv("TF_ACC_MACHINE_HOSTNAME")
	host2 := os.Getenv("TF_ACC_MACHINE_HOSTNAME_2")
	tagName := acctest.RandomWithPrefix("tf-mt-shared")

	resource.Test(t, resource.TestCase{
		PreCheck:     func() { testutils.PreCheck(t, []string{"TF_ACC_MACHINE_HOSTNAME", "TF_ACC_MACHINE_HOSTNAME_2"}) },
		Providers:    testutils.TestAccProviders,
		CheckDestroy: testAccCheckMAASMachineTagDestroy,
		ErrorCheck:   func(err error) error { return err },
		Steps: []resource.TestStep{
			{
				Config: testAccMAASMachineTagShared(host1, host2, tagName),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckMAASMachineTagAttached(host1, tagName),
					testAccCheckMAASMachineTagAttached(host2, tagName),
				),
			},
		},
	})
}

func testAccMAASMachineTag(hostname, tagName string) string {
	return fmt.Sprintf(`
data "maas_machine" "test" {
  hostname = %q
}

resource "maas_tag" "test" {
  name = %q
}

resource "maas_machine_tag" "test" {
  machine = data.maas_machine.test.id
  tag     = maas_tag.test.name
}
`, hostname, tagName)
}

func testAccMAASMachineTagShared(host1, host2, tagName string) string {
	return fmt.Sprintf(`
data "maas_machine" "m1" {
  hostname = %q
}

data "maas_machine" "m2" {
  hostname = %q
}

resource "maas_tag" "shared" {
  name = %q
}

resource "maas_machine_tag" "m1" {
  machine = data.maas_machine.m1.id
  tag     = maas_tag.shared.name
}

resource "maas_machine_tag" "m2" {
  machine = data.maas_machine.m2.id
  tag     = maas_tag.shared.name
}
`, host1, host2, tagName)
}

// testAccCheckMAASMachineTagAttached verifies via the MAAS API that the
// given machine (resolved by hostname) is currently a member of the given
// tag. Reads /tags/<name>/op-machines so it sees the live MAAS state, not
// just Terraform state.
func testAccCheckMAASMachineTagAttached(hostname, tagName string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		conn := testutils.TestAccProvider.Meta().(*maas.ClientConfig).Client

		machines, err := conn.Tag.GetMachines(tagName)
		if err != nil {
			return fmt.Errorf("Tag.GetMachines(%s): %w", tagName, err)
		}

		for _, m := range machines {
			if m.Hostname == hostname || m.FQDN == hostname {
				return nil
			}
		}

		names := make([]string, 0, len(machines))
		for _, m := range machines {
			names = append(names, m.Hostname)
		}

		return fmt.Errorf("expected machine %q to be a member of tag %q; current members: %v", hostname, tagName, names)
	}
}

func testAccCheckMAASMachineTagDestroy(s *terraform.State) error {
	conn := testutils.TestAccProvider.Meta().(*maas.ClientConfig).Client

	for _, rs := range s.RootModule().Resources {
		if rs.Type != "maas_machine_tag" {
			continue
		}

		parts := strings.SplitN(rs.Primary.ID, "/", 2)
		if len(parts) != 2 {
			continue
		}

		systemID, tagName := parts[0], parts[1]

		machines, err := conn.Tag.GetMachines(tagName)
		if err != nil {
			// 404 on tag means the tag itself was destroyed — fine.
			if strings.Contains(err.Error(), "404") {
				continue
			}

			return err
		}

		for _, m := range machines {
			if m.SystemID == systemID {
				return fmt.Errorf("maas_machine_tag (%s) still attached after destroy", rs.Primary.ID)
			}
		}
	}

	return nil
}
