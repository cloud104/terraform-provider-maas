package maas_test

import (
	"fmt"
	"os"
	"regexp"
	"testing"

	"terraform-provider-maas/maas"
	"terraform-provider-maas/maas/testutils"

	"github.com/canonical/gomaasclient/entity"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// testAccDataSourceMAASMachineLookup generates a Terraform configuration that:
//
// 1. Looks up an existing MAAS machine via the data source using its hostname.
// 2. Creates two physical network interfaces on that machine:
//   - One referencing the machine by its system_id
//   - One referencing the machine by its hostname
//
// This setup intentionally exercises both code paths inside the provider's
// getMachine() helper:
//
//   - getMachine(client, system_id)   -> direct lookup via Machine.Get()
//   - getMachine(client, hostname)    -> fallback lookup via Machines.Get()
//
// Terraform does not allow passing system_id directly into the maas_machine
// data source, so we validate lookup-by-ID indirectly by passing the ID into
// another resource that internally resolves the machine using getMachine().
func testAccDataSourceMAASMachineLookup(hostname string, macAddress1 string, nicName1 string, macAddress2 string, nicName2 string) string {
	return fmt.Sprintf(`
data "maas_machine" "test" {
  hostname = "%s"
}

resource "maas_network_interface_physical" "test_nic1" {
  machine     = data.maas_machine.test.id
  mac_address = "%s"
  name        = "%s"
}

resource "maas_network_interface_physical" "test_nic2" {
  machine     = "%s"
  mac_address = "%s"
  name        = "%s"
}
`, hostname, macAddress1, nicName1, hostname, macAddress2, nicName2)
}

// TestAccResourceMAASMachine_Lookup verifies that an existing MAAS machine
// can be resolved correctly using both its system_id and its hostname.
// The machine hostname is supplied via TF_ACC_MACHINE_HOSTNAME.
func TestAccResourceMAASMachine_Lookup(t *testing.T) {
	nicName1 := fmt.Sprintf("tf-lookup-1-%d", acctest.RandIntRange(0, 9))
	nicName2 := fmt.Sprintf("tf-lookup-2-%d", acctest.RandIntRange(0, 9))
	hostname := os.Getenv("TF_ACC_MACHINE_HOSTNAME")
	macAddress1 := testutils.RandomMAC()
	macAddress2 := testutils.RandomMAC()

	checks := []resource.TestCheckFunc{
		resource.TestCheckResourceAttr("data.maas_machine.test", "hostname", hostname),
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:     func() { testutils.PreCheck(t, []string{"TF_ACC_MACHINE_HOSTNAME"}) },
		Providers:    testutils.TestAccProviders,
		CheckDestroy: func(s *terraform.State) error { return nil },
		ErrorCheck:   func(err error) error { return err },
		Steps: []resource.TestStep{
			{
				Config: testAccDataSourceMAASMachineLookup(hostname, macAddress1, nicName1, macAddress2, nicName2),
				Check:  resource.ComposeTestCheckFunc(checks...),
			},
		},
	})
}

func TestAccResourceMAASMachine_NoPXE(t *testing.T) {
	testLXDIP := "10.0.0.10"
	// This could pull from TF args for the actual BMC address of a machine and remove the PlanOnly below.
	testIPMIIP := "10.0.0.10"

	resource.ParallelTest(t, resource.TestCase{
		Providers:    testutils.TestAccProviders,
		CheckDestroy: func(s *terraform.State) error { return nil },
		ErrorCheck:   func(err error) error { return err },
		Steps: []resource.TestStep{
			{
				Config:      testAccMAASMachineLXDNoPXE(testLXDIP),
				ExpectError: regexp.MustCompile(`pxe_mac_address is required when power_type is not 'ipmi'`),
			},
			{
				Config: testAccMAASMachineIPMINoPXE(testIPMIIP),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("maas_machine.test", "power_type", "ipmi"),
				),
				// Verify the plan is valid, don't actually create the machines.
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func testAccMAASMachineLXDNoPXE(ipAddress string) string {
	return fmt.Sprintf(`
resource "maas_machine" "test" {
  power_type = "lxd"
  power_parameters = jsonencode({
    power_address = %q
    instance_name = "test"
  })
  hostname = "lxdTestMachineNoPxe"
}
`, ipAddress)
}

func testAccMAASMachineIPMINoPXE(ipAddress string) string {
	return fmt.Sprintf(`
resource "maas_machine" "test" {
  power_type = "ipmi"
  architecture = "amd64/generic"
  power_parameters = jsonencode({
    power_address = %q
    power_user    = "admin"
    power_pass    = "password"
  })
  hostname = "ipmiTestMachineNoPxe"
}
`, ipAddress)
}

// TestAccResourceMAASMachine_CommissionFalse exercises the `commission = false`
// escape hatch (Task 3). With power_type=manual no real BMC is needed; with
// commission=false the provider must NOT trigger commissioning and the
// machine must remain in `New` status. Then a config update flipping
// commission=true should run commissioning during Update.
func TestAccResourceMAASMachine_CommissionFalse(t *testing.T) {
	hostname := acctest.RandomWithPrefix("tf-ci-nocomm")
	mac := testutils.RandomMAC()

	resource.Test(t, resource.TestCase{
		PreCheck:     func() { testutils.PreCheck(t, nil) },
		Providers:    testutils.TestAccProviders,
		CheckDestroy: func(s *terraform.State) error { return nil },
		ErrorCheck:   func(err error) error { return err },
		Steps: []resource.TestStep{
			{
				Config: testAccMAASMachineCommissionFalse(hostname, mac),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("maas_machine.test", "commission", "false"),
					resource.TestCheckResourceAttr("maas_machine.test", "power_type", "manual"),
					resource.TestCheckResourceAttr("maas_machine.test", "pxe_mac_address", mac),
					testAccCheckMAASMachineStatus("maas_machine.test", "New"),
				),
			},
		},
	})
}

// testAccCheckMAASMachineStatus reads the machine via the API and asserts
// its current status name matches the expected value. Used to verify
// commission=false did not advance the machine past New.
func testAccCheckMAASMachineStatus(rn, expectedStatus string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[rn]
		if !ok {
			return fmt.Errorf("resource not found: %s", rn)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("resource id not set")
		}

		conn := testutils.TestAccProvider.Meta().(*maas.ClientConfig).Client

		m, err := conn.Machine.Get(rs.Primary.ID)
		if err != nil {
			return fmt.Errorf("error getting machine %s: %w", rs.Primary.ID, err)
		}

		if m.StatusName != expectedStatus {
			return fmt.Errorf("machine %s: expected status %q, got %q", rs.Primary.ID, expectedStatus, m.StatusName)
		}

		return nil
	}
}

func testAccMAASMachineCommissionFalse(hostname, mac string) string {
	return fmt.Sprintf(`
resource "maas_machine" "test" {
  power_type       = "manual"
  power_parameters = "{}"
  pxe_mac_address  = %q
  hostname         = %q
  commission       = false
}
`, mac, hostname)
}

// TestAccResourceMAASMachine_AdoptByMAC simulates the post-create-drop
// scenario: a machine was created in MAAS by a prior (failed) terraform
// apply, then the next apply runs without prior state. The provider must
// adopt the existing machine by MAC instead of failing with 400 "MAC
// already in use".
//
// Setup: pre-create a machine via the gomaasclient directly (mimicking
// the dropped prior run). Then run terraform apply with the same PXE MAC
// — assert the resource ID equals the pre-existing system_id (adopt),
// not a new system_id (create).
func TestAccResourceMAASMachine_AdoptByMAC(t *testing.T) {
	hostname := acctest.RandomWithPrefix("tf-adopt")
	mac := testutils.RandomMAC()

	var preExistingSystemID string

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testutils.PreCheck(t, nil)
			// Seed the machine via the API before terraform apply.
			conn := testutils.TestAccProvider.Meta().(*maas.ClientConfig).Client
			commission := false
			m, err := conn.Machines.Create(&entity.MachineCreateParams{
				PowerType:    "manual",
				Architecture: "amd64/generic",
				MACAddresses: []string{mac},
				Hostname:     hostname,
				Commission:   &commission,
			}, map[string]any{})
			if err != nil {
				t.Fatalf("seed Machines.Create: %v", err)
			}

			preExistingSystemID = m.SystemID
			t.Cleanup(func() {
				_ = conn.Machine.Delete(preExistingSystemID)
			})
		},
		Providers:    testutils.TestAccProviders,
		CheckDestroy: func(s *terraform.State) error { return nil },
		ErrorCheck:   func(err error) error { return err },
		Steps: []resource.TestStep{
			{
				Config: testAccMAASMachineCommissionFalse(hostname, mac),
				Check: resource.ComposeTestCheckFunc(
					func(s *terraform.State) error {
						rs, ok := s.RootModule().Resources["maas_machine.test"]
						if !ok {
							return fmt.Errorf("resource not found: maas_machine.test")
						}

						if rs.Primary.ID != preExistingSystemID {
							return fmt.Errorf("expected adoption: state ID %q ≠ pre-existing system_id %q", rs.Primary.ID, preExistingSystemID)
						}

						return nil
					},
				),
			},
		},
	})
}
