package maas

import (
	"context"
	"fmt"
	"strings"

	"github.com/canonical/gomaasclient/client"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// resourceMAASMachineTag is an association resource that attaches a single
// machine to a single existing MAAS tag. It deliberately does NOT own the
// tag itself — that's `maas_tag`'s job — and it does NOT manage the full
// membership list. Each instance owns exactly one (machine, tag) row.
//
// Why a separate resource instead of `maas_tag.machines`: `maas_tag.machines`
// has full-list replacement semantics (see resource_maas_tag.go:127 — Update
// adds the desired set and then explicitly RemoveMachines() everything else).
// When N callers each manage their own slice of a shared tag, every apply
// flaps the tag's membership to that caller's view. This resource lets each
// caller own exactly one row, so concurrent attachments compose cleanly.
func resourceMAASMachineTag() *schema.Resource {
	return &schema.Resource{
		Description:   "Attaches a single MAAS machine to an existing MAAS tag. Use this instead of `maas_tag.machines` when multiple callers need to share a tag — each `maas_machine_tag` owns exactly one (machine, tag) row, avoiding the full-list replacement semantics of `maas_tag.machines`.",
		CreateContext: resourceMachineTagCreate,
		ReadContext:   resourceMachineTagRead,
		DeleteContext: resourceMachineTagDelete,
		Importer: &schema.ResourceImporter{
			StateContext: func(ctx context.Context, d *schema.ResourceData, meta any) ([]*schema.ResourceData, error) {
				systemID, tagName, err := splitMachineTagID(d.Id())
				if err != nil {
					return nil, err
				}

				c := meta.(*ClientConfig).Client

				if _, err := getMachine(c, systemID); err != nil {
					return nil, err
				}

				if _, err := c.Tag.Get(tagName); err != nil {
					return nil, err
				}

				if err := d.Set("machine", systemID); err != nil {
					return nil, err
				}

				if err := d.Set("tag", tagName); err != nil {
					return nil, err
				}

				return []*schema.ResourceData{d}, nil
			},
		},
		Schema: map[string]*schema.Schema{
			"machine": {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "The identifier (system ID, hostname, or FQDN) of the machine to attach.",
			},
			"tag": {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "The name of the MAAS tag to attach the machine to. The tag must already exist (typically managed by a `maas_tag` resource).",
			},
		},
	}
}

func resourceMachineTagCreate(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*ClientConfig).Client

	tagName := d.Get("tag").(string)

	machine, err := getMachine(c, d.Get("machine").(string))
	if err != nil {
		return diag.FromErr(err)
	}

	// Confirm the tag exists upfront so we surface a precise error rather
	// than a generic 404 from update_nodes.
	if _, err := c.Tag.Get(tagName); err != nil {
		return diag.FromErr(fmt.Errorf("tag %q lookup failed (does it exist?): %w", tagName, err))
	}

	if err := c.Tag.AddMachines(tagName, []string{machine.SystemID}); err != nil {
		return diag.FromErr(err)
	}

	d.SetId(joinMachineTagID(machine.SystemID, tagName))

	return resourceMachineTagRead(ctx, d, meta)
}

func resourceMachineTagRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*ClientConfig).Client

	systemID, tagName, err := splitMachineTagID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	attached, err := isMachineTagged(c, tagName, systemID)
	if err != nil {
		return unsetIfNotFoundError(d, err)
	}

	if !attached {
		d.SetId("")
		return nil
	}

	if err := d.Set("machine", systemID); err != nil {
		return diag.FromErr(err)
	}

	if err := d.Set("tag", tagName); err != nil {
		return diag.FromErr(err)
	}

	return nil
}

func resourceMachineTagDelete(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*ClientConfig).Client

	systemID, tagName, err := splitMachineTagID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	if err := c.Tag.RemoveMachines(tagName, []string{systemID}); err != nil {
		// MAAS returns 404 when the tag is already gone; treat as success
		// so destroy paths are idempotent.
		return unsetIfNotFoundError(d, err)
	}

	return nil
}

// isMachineTagged reports whether the given system ID is currently attached
// to the named tag.
func isMachineTagged(c *client.Client, tagName, systemID string) (bool, error) {
	machines, err := c.Tag.GetMachines(tagName)
	if err != nil {
		return false, err
	}

	for _, m := range machines {
		if m.SystemID == systemID {
			return true, nil
		}
	}

	return false, nil
}

func joinMachineTagID(systemID, tagName string) string {
	return fmt.Sprintf("%s/%s", systemID, tagName)
}

// splitMachineTagID splits the resource ID into (systemID, tagName).
// IDs are of the form "<system_id>/<tag_name>"; tag names may not contain
// "/" per MAAS validation, so a single split is unambiguous.
func splitMachineTagID(id string) (string, string, error) {
	parts := strings.SplitN(id, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid maas_machine_tag id %q: expected <system_id>/<tag_name>", id)
	}

	return parts[0], parts[1], nil
}

