package provider_test

import (
	"fmt"
	"strings"
	"testing"

	apiv1 "github.com/gpupaas-ai/gpupaas-go/apis/v1alpha1"
	"github.com/gpupaas-ai/gpupaas-go/mock/clusterapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// A blueprint change is an upgrade, not an edit of the spec: the provider sends it to the cluster upgrade API, the one
// the console uses, and not in the apply POST. Anything else changed in the same apply is sent after the upgrade.
func TestAccMKSCluster_blueprintChangeUsesTheUpgradeAPI(t *testing.T) {
	srv := newMKSMockForBlueprint(t)
	var upgrades, applies int
	snapshot := func(_ *terraform.State) error {
		upgrades, applies = countUpgrades(srv), countMKS(srv, "POST ")-countUpgrades(srv)
		return nil
	}
	blueprint := func(version string) string {
		return fmt.Sprintf("    blueprint = { name = %q, version = %q }\n", "minimal", version)
	}
	expectUpgrade := func(version string, wantUpgrades int) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(mksAddr, "spec.blueprint.version", version),
			checkCluster(srv, func(c *apiv1.MKSCluster) error {
				if c.Spec.Blueprint == nil || c.Spec.Blueprint.Name != "minimal" || c.Spec.Blueprint.Version != version {
					return fmt.Errorf("blueprint on the API: %+v", c.Spec.Blueprint)
				}
				return nil
			}),
			func(_ *terraform.State) error {
				if n := countUpgrades(srv) - upgrades; n != wantUpgrades {
					return fmt.Errorf("%d upgrade calls for the change, want %d (requests: %v)", n, wantUpgrades, srv.Requests())
				}
				if n := countMKS(srv, "POST ") - countUpgrades(srv) - applies; n != 0 {
					return fmt.Errorf("the blueprint change was also sent through the apply POST (%d applies)", n)
				}
				return nil
			},
		)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkMKSGone(srv),
		Steps: []resource.TestStep{
			{
				Config: clusterConfig(srv.URL, "1.35", blueprint("latest"), ""),
				Check:  snapshot,
			},
			{
				Config: clusterConfig(srv.URL, "1.35", blueprint("3.1.12"), ""),
				Check:  expectUpgrade("3.1.12", 1),
			},
			{
				// Same configuration again: nothing is planned, nothing is sent.
				PreConfig: func() { upgrades, applies = countUpgrades(srv), countMKS(srv, "POST ")-countUpgrades(srv) },
				Config:    clusterConfig(srv.URL, "1.35", blueprint("3.1.12"), ""),
				Check:     expectUpgrade("3.1.12", 0),
			},
			{
				// The blueprint and the tags change together: one upgrade, then the tags in place.
				PreConfig: func() { upgrades, applies = countUpgrades(srv), countMKS(srv, "POST ")-countUpgrades(srv) },
				Config:    clusterConfig(srv.URL, "1.35", blueprint("3.1.13")+"    tags = { team = \"ml\" }\n", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					expectUpgrade("3.1.13", 1),
					resource.TestCheckResourceAttr(mksAddr, "spec.tags.team", "ml"),
				),
			},
		},
	})
}

func newMKSMockForBlueprint(t *testing.T) *clusterapi.Server {
	t.Helper()
	srv, _ := newMKSMock(t, clusterapi.Options{})
	return srv
}

func countUpgrades(srv *clusterapi.Server) int {
	n := 0
	for _, r := range srv.Requests() {
		if strings.HasPrefix(r, "POST ") && strings.Contains(strings.SplitN(r, "?", 2)[0], "/upgrade") {
			n++
		}
	}
	return n
}
