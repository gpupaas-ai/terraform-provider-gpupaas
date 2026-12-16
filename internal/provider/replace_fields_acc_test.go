package provider_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/gpupaas-ai/gpupaas-go/mock/bmapi"
	"github.com/gpupaas-ai/gpupaas-go/mock/vmapi"
)

// The platform cannot change these values after a machine is created. Terraform's standard answer is a plan that
// says "must be replaced", not an in-place update the platform would ignore, so each of them replaces the machine
// when it is edited, and a repeated plan with the same value stays empty.
func TestAccBareMetal_fieldsThePlatformCannotChangeReplaceTheMachine(t *testing.T) {
	cases := []struct{ name, before, after string }{
		{"vpc", `    vpc = "vpc-a"`, `    vpc = "vpc-b"`},
		{"subnet", `    subnet = "sn-a"`, `    subnet = "sn-b"`},
		{"contract_term", `    contract_term = 12`, `    contract_term = 36`},
		{"hss_storage", `    hss_storage = "hss-a"`, `    hss_storage = "hss-b"`},
		{"object_storage", `    object_storage = "obj-a"`, `    object_storage = "obj-b"`},
		{"user_data", `    user_data = "#cloud-config\n# a"`, `    user_data = "#cloud-config\n# b"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, _ := newBMMock(t, bmapi.Options{})
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoFactories(),
				CheckDestroy:             checkBMGone(srv),
				Steps: []resource.TestStep{
					{Config: bmConfig(srv.URL, c.before, "")},
					{Config: bmConfig(srv.URL, c.before, ""), PlanOnly: true}, // the same value: nothing to do
					{
						Config: bmConfig(srv.URL, c.after, ""),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(bmAddr, plancheck.ResourceActionDestroyBeforeCreate)},
						},
						Check: func(_ *terraform.State) error {
							if n := countBM(srv, "DELETE "); n != 1 {
								return fmt.Errorf("%d deletes after changing %s, want 1", n, c.name)
							}
							return nil
						},
					},
				},
			})
		})
	}
}

// A VM keeps the VPC and subnet it was created in.
func TestAccVM_changingTheVPCOrSubnetReplacesTheVM(t *testing.T) {
	for _, c := range []struct{ name, before, after string }{
		{"vpc", `    vpc = "vpc-a"`, `    vpc = "vpc-b"`},
		{"subnet", `    subnet = "sn-a"`, `    subnet = "sn-b"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, _ := newVMMock(t, vmapi.Options{})
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoFactories(),
				CheckDestroy:             checkVMGone(srv),
				Steps: []resource.TestStep{
					{Config: vmConfig(srv.URL, c.before, "")},
					{Config: vmConfig(srv.URL, c.before, ""), PlanOnly: true},
					{
						Config: vmConfig(srv.URL, c.after, ""),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(vmAddr, plancheck.ResourceActionDestroyBeforeCreate)},
						},
					},
				},
			})
		})
	}
}

// A value the platform has no record of must not force a replacement: a machine that was imported has no stored
// cloud-init, and setting one later is not an edit of an existing script.
func TestAccBareMetal_userDataSetAfterTheFactDoesNotReplaceTheMachine(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkBMGone(srv),
		Steps: []resource.TestStep{
			{Config: bmConfig(srv.URL, "", "")},
			{
				Config: bmConfig(srv.URL, `    user_data = "#cloud-config"`, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(bmAddr, plancheck.ResourceActionUpdate)},
				},
			},
		},
	})
}

// The platform stores a machine's display name and description at create and ignores a later edit, so an edit
// replaces the machine; a plan with the same values is empty.
func TestAccBareMetal_displayNameAndDescriptionReplaceTheMachine(t *testing.T) {
	meta := func(display, desc string) string {
		return strings.Replace(bmConfig("URL", "", ""), "    name      = \"b1\"\n", "    name      = \"b1\"\n    display_name = \""+display+"\"\n    description  = \""+desc+"\"\n", 1)
	}
	for _, c := range []struct{ name, d1, s1, d2, s2 string }{
		{"display_name", "one", "same", "two", "same"},
		{"description", "same", "one", "same", "two"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, _ := newBMMock(t, bmapi.Options{})
			cfg := func(d, s string) string { return strings.ReplaceAll(meta(d, s), "URL", srv.URL) }
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoFactories(),
				CheckDestroy:             checkBMGone(srv),
				Steps: []resource.TestStep{
					{Config: cfg(c.d1, c.s1)},
					{Config: cfg(c.d1, c.s1), PlanOnly: true},
					{
						Config: cfg(c.d2, c.s2),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(bmAddr, plancheck.ResourceActionDestroyBeforeCreate)},
						},
					},
				},
			})
		})
	}
}
