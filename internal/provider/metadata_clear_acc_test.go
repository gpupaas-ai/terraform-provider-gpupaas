package provider_test

import (
	"fmt"
	"strings"
	"testing"

	apiv1 "github.com/gpupaas-ai/gpupaas-go/apis/v1alpha1"
	"github.com/gpupaas-ai/gpupaas-go/mock/vmapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// RC-57827: deleting description, labels or annotations from the configuration must clear them. They are
// Optional+Computed (the platform adds entries of its own), so before the fix the plan said "No changes".

func wsMetaConfig(url, extra string) string {
	return devConfig(url, fmt.Sprintf(`
resource "gpupaas_workspace" "w" {
  metadata = {
    name    = "team-a"
    project = %q
%s  }
}
`, testProject, extra))
}

const wsFullMeta = `    description = "created by terraform"
    labels      = { env = "qc", team = "a" }
    annotations = { purpose = "validation" }
`

func TestAccWorkspace_removingMetadataFromTheConfigClearsIt(t *testing.T) {
	srv := newDevMock(t)
	stored := func(check func(desc string, labels, annotations map[string]string) error) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			w := srv.Workspace(testProject, "team-a")
			if w == nil {
				return fmt.Errorf("workspace team-a does not exist")
			}
			return check(w.Metadata.Description, w.Metadata.Labels, w.Metadata.Annotations)
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{
				Config: wsMetaConfig(srv.URL, wsFullMeta),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(wsAddr, "metadata.description", "created by terraform"),
					resource.TestCheckResourceAttr(wsAddr, "metadata.labels.env", "qc"),
					resource.TestCheckResourceAttr(wsAddr, "metadata.annotations.purpose", "validation"),
				),
			},
			{
				// The lines are deleted: the plan is an in-place update, not "No changes".
				Config: wsMetaConfig(srv.URL, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(wsAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(wsAddr, "metadata.description"),
					resource.TestCheckResourceAttr(wsAddr, "metadata.labels.%", "0"),
					resource.TestCheckResourceAttr(wsAddr, "metadata.annotations.%", "0"),
					stored(func(desc string, labels, annotations map[string]string) error {
						if desc != "" || len(labels) != 0 || len(annotations) != 0 {
							return fmt.Errorf("the platform still holds description %q, labels %v, annotations %v", desc, labels, annotations)
						}
						return nil
					}),
				),
			},
			{
				// After the apply the plan is clean.
				Config:   wsMetaConfig(srv.URL, ""),
				PlanOnly: true,
			},
			{
				// Setting them again works, and clearing them again works.
				Config: wsMetaConfig(srv.URL, wsFullMeta),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(wsAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(wsAddr, "metadata.description", "created by terraform"),
			},
			{Config: wsMetaConfig(srv.URL, wsFullMeta), PlanOnly: true},
			{
				Config: wsMetaConfig(srv.URL, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(wsAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckNoResourceAttr(wsAddr, "metadata.description"),
			},
			{Config: wsMetaConfig(srv.URL, ""), PlanOnly: true},
		},
	})
}

// Each of the three clears on its own: removing the labels leaves the description and annotations alone.
func TestAccWorkspace_removingOneMetadataValueLeavesTheOthers(t *testing.T) {
	srv := newDevMock(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{Config: wsMetaConfig(srv.URL, wsFullMeta)},
			{
				Config: wsMetaConfig(srv.URL, "    description = \"created by terraform\"\n    annotations = { purpose = \"validation\" }\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(wsAddr, "metadata.description", "created by terraform"),
					resource.TestCheckResourceAttr(wsAddr, "metadata.labels.%", "0"),
					resource.TestCheckResourceAttr(wsAddr, "metadata.annotations.purpose", "validation"),
				),
			},
			{Config: wsMetaConfig(srv.URL, "    description = \"created by terraform\"\n    annotations = { purpose = \"validation\" }\n"), PlanOnly: true},
			{
				Config: wsMetaConfig(srv.URL, "    annotations = { purpose = \"validation\" }\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(wsAddr, "metadata.description"),
					resource.TestCheckResourceAttr(wsAddr, "metadata.annotations.purpose", "validation"),
				),
			},
			{Config: wsMetaConfig(srv.URL, "    annotations = { purpose = \"validation\" }\n"), PlanOnly: true},
		},
	})
}

// Regression guard: a value nobody configured is never cleared. A workspace without description, labels or
// annotations plans nothing, before and after an unrelated edit.
func TestAccWorkspace_neverConfiguredMetadataIsLeftAlone(t *testing.T) {
	srv := newDevMock(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{Config: wsMetaConfig(srv.URL, "")},
			{Config: wsMetaConfig(srv.URL, ""), PlanOnly: true},
			{
				// The platform gets a label out of band (the console, another tool). It was never in the configuration.
				PreConfig: func() {
					w := srv.Workspace(testProject, "team-a")
					if w.Metadata.Labels == nil {
						w.Metadata.Labels = map[string]string{}
					}
					w.Metadata.Labels["added-elsewhere"] = "yes"
				},
				Config:   wsMetaConfig(srv.URL, ""),
				PlanOnly: true,
			},
		},
	})
}

// The same for a VM: description (kept by Terraform only) and labels clear when removed from the configuration.
func TestAccVM_removingMetadataFromTheConfigClearsIt(t *testing.T) {
	srv, _ := newVMMock(t, vmapi.Options{})
	with := func(extra string) string {
		return strings.Replace(vmConfig(srv.URL, "", ""), `    workspace = "ws"`, "    workspace = \"ws\"\n"+extra, 1)
	}
	const full = "    description = \"web tier\"\n    labels      = { env = \"qc\" }\n"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkVMGone(srv),
		Steps: []resource.TestStep{
			{Config: with(full), Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(vmAddr, "metadata.description", "web tier"),
				resource.TestCheckResourceAttr(vmAddr, "metadata.labels.env", "qc"))},
			{
				Config: with(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(vmAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(vmAddr, "metadata.description"),
					resource.TestCheckNoResourceAttr(vmAddr, "metadata.labels.env"),
					checkVM(srv, func(v *apiv1.VMInstance) error {
						if _, ok := v.Metadata.Labels["env"]; ok {
							return fmt.Errorf("the platform still holds the env label: %v", v.Metadata.Labels)
						}
						return nil
					}),
				),
			},
			{Config: with(""), PlanOnly: true},
		},
	})
}

// RC-57827 (Deepan's retest): description = "" must stay stable. The platform drops an empty description,
// so a read returned nothing, the state became null, and every later plan wanted to set "" again.
func TestAccWorkspace_emptyDescriptionStaysStable(t *testing.T) {
	srv := newDevMock(t)
	empty := wsMetaConfig(srv.URL, `    description = ""
`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{Config: wsMetaConfig(srv.URL, `    description = "first"
`)},
			{
				Config: empty,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(wsAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(wsAddr, "metadata.description", ""),
			},
			{
				// Refresh reads the platform again: the plan must stay empty.
				Config: empty,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(wsAddr, "metadata.description", ""),
			},
		},
	})
}
