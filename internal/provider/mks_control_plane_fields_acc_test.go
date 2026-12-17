package provider_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/mock/clusterapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The control plane takes labels, annotations, taints, a dedicated flag and component overrides, and the cluster takes
// kubelet arguments. They are sent on create, an edit is an in-place update, an unchanged configuration plans nothing,
// and removing them from the configuration clears what Terraform set (dedicated stays: it cannot change).
func TestAccMKSCluster_controlPlaneFieldsAndKubelet(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{})
	cfg := func(maxpods, auditAge string, withAll bool) string {
		// dedicated is fixed once the cluster exists, so every step keeps it.
		cp, spec := "\n      dedicated = true", ""
		if withAll {
			cp += fmt.Sprintf(`
      labels    = { role = "control" }
      taints    = [{ key = "cp", value = "only", effect = "NoSchedule" }]
      component_overrides = {
        kube_apiserver = {
          extra_args    = { audit-log-maxage = %q }
          extra_volumes = "- name: audit"
        }
        kube_scheduler = { extra_args = { v = "2" } }
      }`, auditAge)
			spec = fmt.Sprintf(`    kubelet = { extra_args = { maxpods = %q } }`, maxpods)
		}
		return poolsConfigWith(srv.URL, "1.35", cp+"\n"+cpNetwork, gpuPool(""), spec, "")
	}
	held := func(maxpods, auditAge string, cleared bool) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			c := srv.Cluster(testProject, mksWorkspace, "c1")
			if c == nil {
				return fmt.Errorf("cluster c1 does not exist")
			}
			cp := c.Spec.ControlPlane
			if cleared {
				if c.Spec.Kubelet != nil || cp.ComponentOverrides != nil || len(cp.Labels["role"]) > 0 || len(cp.Taints) > 0 {
					return fmt.Errorf("Terraform-managed values were not cleared: kubelet %+v, overrides %+v, labels %v, taints %v", c.Spec.Kubelet, cp.ComponentOverrides, cp.Labels, cp.Taints)
				}
				return nil
			}
			if c.Spec.Kubelet == nil || c.Spec.Kubelet.ExtraArgs["maxpods"] != maxpods {
				return fmt.Errorf("kubelet on the platform = %+v, want maxpods %q", c.Spec.Kubelet, maxpods)
			}
			co := cp.ComponentOverrides
			if co == nil || co.KubeAPIServer == nil || co.KubeAPIServer.ExtraArgs["audit-log-maxage"] != auditAge || co.KubeAPIServer.ExtraVolumes != "- name: audit" || co.KubeScheduler == nil || co.KubeScheduler.ExtraArgs["v"] != "2" {
				return fmt.Errorf("component overrides on the platform = %+v", co)
			}
			if cp.Dedicated == nil || !*cp.Dedicated || cp.Labels["role"] != "control" || len(cp.Taints) != 1 {
				return fmt.Errorf("control plane on the platform: dedicated %v, labels %v, taints %v", cp.Dedicated, cp.Labels, cp.Taints)
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkMKSGone(srv),
		Steps: []resource.TestStep{
			{
				Config: cfg("100", "7", true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(mksAddr, "spec.kubelet.extra_args.maxpods", "100"),
					resource.TestCheckResourceAttr(mksAddr, "spec.control_plane.dedicated", "true"),
					resource.TestCheckResourceAttr(mksAddr, "spec.control_plane.component_overrides.kube_apiserver.extra_args.audit-log-maxage", "7"),
					held("100", "7", false)),
			},
			{
				// The same configuration again: nothing to do.
				Config:   cfg("100", "7", true),
				PlanOnly: true,
			},
			{
				Config: cfg("110", "14", true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(mksAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(mksAddr, "spec.kubelet.extra_args.maxpods", "110"),
					held("110", "14", false)),
			},
			{
				// Removed from the configuration: cleared on the platform, and the next plan is empty.
				Config: cfg("", "", false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(mksAddr, plancheck.ResourceActionUpdate)},
				},
				Check: held("", "", true),
			},
			{
				Config:   cfg("", "", false),
				PlanOnly: true,
			},
		},
	})
}

// A dedicated control plane runs no workloads: with no worker pool the plan fails.
func TestAccMKSCluster_dedicatedNeedsAWorkerPool(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{
				Config:      poolsConfigWith(srv.URL, "1.35", "      dedicated = true\n"+cpNetwork, "", "", ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`A dedicated control plane needs\s+a\s+worker\s+pool`),
			},
			{
				// With a pool it plans.
				Config:             poolsConfigWith(srv.URL, "1.35", "      dedicated = true\n"+cpNetwork, gpuPool(""), "", ""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// There is no forced delete for users: the platform allows it for operations administrators only, so force_destroy is gone.
func TestAccMKSCluster_forceDestroyIsNotAnArgument(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{
				Config:      poolsConfigWith(srv.URL, "1.35", cpNetwork, "", "", "  force_destroy = true"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Unsupported argument.*force_destroy`),
			},
		},
	})
}

// The platform installs the SSH key when the cluster is created and cannot change it (Bhargav: ssh key and passwords are
// day 0 only), so naming another key replaces the cluster. The key resource itself still updates in place.
func TestAccMKSCluster_namingAnotherSSHKeyReplacesTheCluster(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{SSHKeys: []string{"mine", "other"}})
	cfg := poolsConfig(srv.URL, "1.35", cpNetwork, gpuPool(""))
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkMKSGone(srv),
		Steps: []resource.TestStep{
			{Config: cfg, Check: resource.TestCheckResourceAttr(mksAddr, "spec.control_plane.ssh_key", "mine")},
			{Config: cfg, PlanOnly: true}, // the same key: nothing to do
			{
				Config: strings.Replace(cfg, `ssh_key    = "mine"`, `ssh_key    = "other"`, 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(mksAddr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(mksAddr, "spec.control_plane.ssh_key", "other"),
					func(_ *terraform.State) error {
						if n := countMKS(srv, "DELETE "); n != 1 {
							return fmt.Errorf("%d deletes after another key, want 1", n)
						}
						return nil
					},
				),
			},
		},
	})
}
