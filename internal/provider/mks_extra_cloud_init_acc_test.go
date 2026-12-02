package provider_test

import (
	"fmt"
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/mock/clusterapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// RC-57864: spec.extra_cloud_init is one cloud-init value for the whole cluster. It is sent on create, an edit is an
// in place update, an unchanged value plans nothing, and removing it from the configuration clears it.
func TestAccMKSCluster_extraCloudInit(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{})
	const first = "#cloud-config\nruncmd:\n  - echo first\n"
	const second = "#cloud-config\nruncmd:\n  - echo second\n"
	cfg := func(v string) string {
		extra := ""
		if v != "" {
			extra = fmt.Sprintf("    extra_cloud_init = %q", v)
		}
		return poolsConfigWith(srv.URL, "1.35", cpNetwork, "", extra, "")
	}
	held := func(want string) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			c := srv.Cluster(testProject, mksWorkspace, "c1")
			if c == nil {
				return fmt.Errorf("cluster c1 does not exist")
			}
			if c.Spec.ExtraCloudInit != want {
				return fmt.Errorf("the platform holds extraCloudInit %q, want %q", c.Spec.ExtraCloudInit, want)
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkMKSGone(srv),
		Steps: []resource.TestStep{
			{
				Config: cfg(first),
				Check:  resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(mksAddr, "spec.extra_cloud_init", first), held(first)),
			},
			{
				// The same value again: nothing to do.
				Config:             cfg(first),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
			{
				Config: cfg(second),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(mksAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(mksAddr, "spec.extra_cloud_init", second), held(second)),
			},
			{
				// Removed from the configuration: cleared on the platform, and the next plan is empty.
				Config: cfg(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(mksAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckNoResourceAttr(mksAddr, "spec.extra_cloud_init"), held("")),
			},
		},
	})
}
