package provider_test

import (
	"fmt"
	"regexp"
	"testing"

	apiv1 "github.com/gpupaas-ai/gpupaas-go/apis/v1alpha1"
	"github.com/gpupaas-ai/gpupaas-go/mock/clusterapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// These tests cover the Kubernetes version of each worker pool, against the mock of a controller that keeps one per
// pool (clusterapi.Options.PerPoolKubernetesVersion). Run them with TF_ACC=1.

func poolVersionMock(t *testing.T) *clusterapi.Server {
	t.Helper()
	prof := mksTestProfile()
	prof.Spec.SupportedKubernetesVersions = []string{"1.37", "1.36", "1.35", "1.34", "1.33"}
	srv, _ := newMKSMock(t, clusterapi.Options{Profiles: []apiv1.MKSClusterProfile{prof}, PerPoolKubernetesVersion: true})
	return srv
}

// poolAt renders a worker pool at a Kubernetes version ("" leaves the version out).
func poolAt(name string, version string) string {
	if version == "" {
		return pool(name, 1)
	}
	return fmt.Sprintf(`{ name = %q, node_count = 1, sku_name = "bmaas-test-1", sku_type = "BMAAS", os_image = "ubuntu-26", network = { vpc = "vpc-a", subnet = "sub-0" }, kubernetes_version = %q }`, name, version)
}

func versionedPoolsConfig(url, clusterVersion string, pools ...string) string {
	list := ""
	for _, p := range pools {
		list += "    " + p + ",\n"
	}
	return clusterConfig(url, clusterVersion, "    worker_pools = [\n"+list+"    ]", "")
}

// versionsOnAPI checks the control plane and the pools of the cluster on the mock.
func versionsOnAPI(srv interface {
	Cluster(project, workspace, name string) *apiv1.MKSCluster
}, controlPlane string, pools map[string]string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		c := srv.Cluster(testProject, mksWorkspace, "c1")
		if c == nil {
			return fmt.Errorf("cluster c1 does not exist on the API")
		}
		if c.Spec.KubernetesVersion != controlPlane {
			return fmt.Errorf("control plane runs %q, want %q", c.Spec.KubernetesVersion, controlPlane)
		}
		got := map[string]string{}
		for _, p := range c.Spec.WorkerPools {
			got[p.Name] = p.KubernetesVersion
		}
		for name, want := range pools {
			if got[name] != want {
				return fmt.Errorf("pool %s runs %q, want %q (all pools: %v)", name, got[name], want, got)
			}
		}
		return nil
	}
}

func TestAccMKSCluster_poolVersionsMoveIndependently(t *testing.T) {
	srv := poolVersionMock(t)
	pool0 := "spec.worker_pools.0.kubernetes_version"
	pool1 := "spec.worker_pools.1.kubernetes_version"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{
				// A new cluster: every pool is created at the control plane's version, and the state shows it.
				Config: versionedPoolsConfig(srv.URL, "1.35", poolAt("a", ""), poolAt("b", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(mksAddr, pool0, "v1.35.4"),
					resource.TestCheckResourceAttr(mksAddr, pool1, "v1.35.4"),
					versionsOnAPI(srv, "v1.35.4", map[string]string{"a": "v1.35.4", "b": "v1.35.4"}),
				),
			},
			{
				// Raise the cluster's version only: the control plane moves, the pools stay where they are.
				Config: versionedPoolsConfig(srv.URL, "1.36", poolAt("a", ""), poolAt("b", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(mksAddr, pool0, "v1.35.4"),
					resource.TestCheckResourceAttr(mksAddr, pool1, "v1.35.4"),
					versionsOnAPI(srv, "v1.36.4", map[string]string{"a": "v1.35.4", "b": "v1.35.4"}),
				),
			},
			{
				// Upgrade pool a on its own; pool b is untouched. The state keeps the form the user wrote.
				Config: versionedPoolsConfig(srv.URL, "1.36", poolAt("a", "1.36"), poolAt("b", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(mksAddr, pool0, "1.36"),
					resource.TestCheckResourceAttr(mksAddr, pool1, "v1.35.4"),
					versionsOnAPI(srv, "v1.36.4", map[string]string{"a": "v1.36.4", "b": "v1.35.4"}),
				),
			},
			{
				// Pool b catches up.
				Config: versionedPoolsConfig(srv.URL, "1.36", poolAt("a", "1.36"), poolAt("b", "1.36")),
				Check:  versionsOnAPI(srv, "v1.36.4", map[string]string{"a": "v1.36.4", "b": "v1.36.4"}),
			},
			{
				// The whole cluster in one apply: the control plane and both pools take one minor version.
				Config: versionedPoolsConfig(srv.URL, "1.37", poolAt("a", "1.37"), poolAt("b", "1.37")),
				Check:  versionsOnAPI(srv, "v1.37.4", map[string]string{"a": "v1.37.4", "b": "v1.37.4"}),
			},
		},
	})
}

func TestAccMKSCluster_poolVersionRulesFailAtPlanTime(t *testing.T) {
	srv := poolVersionMock(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{Config: versionedPoolsConfig(srv.URL, "1.35", poolAt("a", ""))},
			{
				Config:      versionedPoolsConfig(srv.URL, "1.35", poolAt("a", "1.37")),
				ExpectError: regexp.MustCompile(`(?s)one minor version at a time`),
			},
			{
				Config:      versionedPoolsConfig(srv.URL, "1.35", poolAt("a", "1.36")),
				ExpectError: regexp.MustCompile(`(?s)cannot be above the control plane`),
			},
			{
				Config:      versionedPoolsConfig(srv.URL, "1.35", poolAt("a", "1.34")),
				ExpectError: regexp.MustCompile(`(?s)never downgraded`),
			},
			{
				Config:      versionedPoolsConfig(srv.URL, "1.35", poolAt("a", ""), poolAt("c", "1.34")),
				ExpectError: regexp.MustCompile(`(?s)created at the control plane's version`),
			},
			{
				// A new pool is created at the control plane's version, whatever the other pools run.
				Config: versionedPoolsConfig(srv.URL, "1.35", poolAt("a", ""), poolAt("c", "")),
				Check:  versionsOnAPI(srv, "v1.35.4", map[string]string{"a": "v1.35.4", "c": "v1.35.4"}),
			},
		},
	})
}

func TestAccMKSCluster_poolVersionsFollowTheNameNotThePosition(t *testing.T) {
	srv := poolVersionMock(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{Config: versionedPoolsConfig(srv.URL, "1.35", poolAt("a", ""), poolAt("b", ""))},
			{
				// Move the control plane and pool a up; pool b stays.
				Config: versionedPoolsConfig(srv.URL, "1.36", poolAt("a", "1.36"), poolAt("b", "")),
				Check:  versionsOnAPI(srv, "v1.36.4", map[string]string{"a": "v1.36.4", "b": "v1.35.4"}),
			},
			{
				// The pools change places and no version is configured: each keeps its own.
				Config: versionedPoolsConfig(srv.URL, "1.36", poolAt("b", ""), poolAt("a", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					versionsOnAPI(srv, "v1.36.4", map[string]string{"a": "v1.36.4", "b": "v1.35.4"}),
					resource.TestCheckResourceAttr(mksAddr, "spec.worker_pools.0.kubernetes_version", "v1.35.4"),
					resource.TestCheckResourceAttr(mksAddr, "spec.worker_pools.1.kubernetes_version", "1.36"), // kept in the form written in the earlier step
				),
			},
		},
	})
}

// A Kubernetes version change is an upgrade: the control plane goes through the upgrade API with the control plane
// scope, and each pool that moves through it with the node pools scope. None of it is sent through the apply POST.
func TestAccMKSCluster_versionChangeUsesTheUpgradeAPI(t *testing.T) {
	srv := poolVersionMock(t)
	var upgrades, applies int
	snapshot := func() { upgrades, applies = countUpgrades(srv), countMKS(srv, "POST ")-countUpgrades(srv) }
	expect := func(wantUpgrades int) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			if n := countUpgrades(srv) - upgrades; n != wantUpgrades {
				return fmt.Errorf("%d upgrade calls, want %d (requests: %v)", n, wantUpgrades, srv.Requests())
			}
			if n := countMKS(srv, "POST ") - countUpgrades(srv) - applies; n != 0 {
				return fmt.Errorf("the version change was also sent through the apply POST (%d applies)", n)
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkMKSGone(srv),
		Steps: []resource.TestStep{
			{Config: versionedPoolsConfig(srv.URL, "1.35", poolAt("a", ""), poolAt("b", ""))},
			{
				// The control plane alone: one upgrade call, the pools stay.
				PreConfig: snapshot,
				Config:    versionedPoolsConfig(srv.URL, "1.36", poolAt("a", ""), poolAt("b", "")),
				Check:     resource.ComposeAggregateTestCheckFunc(expect(1), versionsOnAPI(srv, "v1.36.4", map[string]string{"a": "v1.35.4", "b": "v1.35.4"})),
			},
			{
				// One pool: one upgrade call.
				PreConfig: snapshot,
				Config:    versionedPoolsConfig(srv.URL, "1.36", poolAt("a", "1.36"), poolAt("b", "")),
				Check:     resource.ComposeAggregateTestCheckFunc(expect(1), versionsOnAPI(srv, "v1.36.4", map[string]string{"a": "v1.36.4", "b": "v1.35.4"})),
			},
			{
				PreConfig: snapshot,
				Config:    versionedPoolsConfig(srv.URL, "1.36", poolAt("a", "1.36"), poolAt("b", "1.36")),
				Check:     expect(1),
			},
			{
				// Control plane and both pools in one apply: the control plane first, then the pools together.
				PreConfig: snapshot,
				Config:    versionedPoolsConfig(srv.URL, "1.37", poolAt("a", "1.37"), poolAt("b", "1.37")),
				Check:     resource.ComposeAggregateTestCheckFunc(expect(2), versionsOnAPI(srv, "v1.37.4", map[string]string{"a": "v1.37.4", "b": "v1.37.4"})),
			},
			{
				// The same configuration again does nothing.
				PreConfig: snapshot,
				Config:    versionedPoolsConfig(srv.URL, "1.37", poolAt("a", "1.37"), poolAt("b", "1.37")),
				Check:     expect(0),
			},
		},
	})
}
