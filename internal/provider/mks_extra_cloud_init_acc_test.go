package provider_test

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/mock/clusterapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// RC-57864: spec.extra_cloud_init is one cloud-init value for the whole cluster, base64-encoded as the API takes it and
// sent as written. It is sent on create, an edit is an
// in place update, an unchanged value plans nothing, and removing it from the configuration clears it.
func TestAccMKSCluster_extraCloudInit(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{})
	const first = "echo first\n"
	const second = "echo second\n"
	cfg := func(v string) string {
		extra := ""
		if v != "" {
			// The attribute holds base64, as the API takes it: the configuration encodes the script.
			extra = fmt.Sprintf("    extra_cloud_init = base64encode(%q)", v)
		}
		return poolsConfigWith(srv.URL, "1.35", cpNetwork, "", extra, "")
	}
	held := func(want string) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			c := srv.Cluster(testProject, mksWorkspace, "c1")
			if c == nil {
				return fmt.Errorf("cluster c1 does not exist")
			}
			// The platform holds the value base64-encoded; the user writes plain text.
			wantWire := ""
			if want != "" {
				wantWire = base64.StdEncoding.EncodeToString([]byte(want))
			}
			if c.Spec.ExtraCloudInit != wantWire {
				return fmt.Errorf("the platform holds extraCloudInit %q, want %q (the base64 of %q)", c.Spec.ExtraCloudInit, wantWire, want)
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
				Check:  resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(mksAddr, "spec.extra_cloud_init", base64.StdEncoding.EncodeToString([]byte(first))), held(first)),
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
				Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(mksAddr, "spec.extra_cloud_init", base64.StdEncoding.EncodeToString([]byte(second))), held(second)),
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

// A plain script is refused at plan time: the API takes the value base64-encoded.
func TestAccMKSCluster_extraCloudInitMustBeBase64(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{
				Config:      poolsConfigWith(srv.URL, "1.35", cpNetwork, "", `    extra_cloud_init = "echo hello"`, ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Value is not base64-encoded`),
			},
		},
	})
}

// A script that starts with a shebang is refused at plan time: the platform writes the shebang itself.
func TestAccMKSCluster_extraCloudInitMustNotStartWithAShebang(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{
				Config:      poolsConfigWith(srv.URL, "1.35", cpNetwork, "", `    extra_cloud_init = base64encode("#!/bin/bash\necho hello\n")`, ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`User data must not start with a shebang`),
			},
		},
	})
}
