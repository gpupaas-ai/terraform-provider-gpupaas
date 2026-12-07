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

// An automatic pool is defined by its bounds: node_count can be left out. The platform starts a new pool at min_nodes and
// the autoscaler owns the size afterwards, so the state has no node_count either and the plan stays empty. A manual pool
// still needs it.
func TestAccMKSCluster_automaticPoolWithoutNodeCount(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{})
	auto := func(min, max int) string {
		return fmt.Sprintf(`{
      name         = "auto"
      scaling_mode = "automatic"
      min_nodes    = %d
      max_nodes    = %d
      sku_name     = "bmaas-test-1"
      sku_type     = "BMAAS"
      os_image     = "ubuntu-26"
      network      = { vpc = "vpc-a", subnet = "sub-1" }
    }`, min, max)
	}
	var posts int
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkMKSGone(srv),
		Steps: []resource.TestStep{
			{
				Config: poolsConfig(srv.URL, "1.35", cpNetwork, auto(2, 4)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(mksAddr, "spec.worker_pools.0.node_count"),
					resource.TestCheckResourceAttr(mksAddr, "spec.worker_pools.0.min_nodes", "2"),
					checkCluster(srv, func(c *apiv1.MKSCluster) error {
						sc := c.Spec.WorkerPools[0].Scaling
						if sc == nil || sc.Mode != "automatic" || sc.Min != 2 || sc.Max != 4 {
							return fmt.Errorf("scaling on the API: %+v", sc)
						}
						return nil
					}),
				),
			},
			{
				// Nothing changed: no write. The pool's size on the platform is not a difference.
				PreConfig: func() { posts = countMKS(srv, "POST ") },
				Config:    poolsConfig(srv.URL, "1.35", cpNetwork, auto(2, 4)),
				Check: func(_ *terraform.State) error {
					if n := countMKS(srv, "POST "); n != posts {
						return fmt.Errorf("an unchanged configuration was sent again (%d POSTs, was %d)", n, posts)
					}
					return nil
				},
			},
			{
				Config: poolsConfig(srv.URL, "1.35", cpNetwork, auto(2, 6)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(mksAddr, "spec.worker_pools.0.max_nodes", "6"),
					resource.TestCheckNoResourceAttr(mksAddr, "spec.worker_pools.0.node_count"),
				),
			},
			{
				// A manual pool without node_count is refused at plan time.
				Config:      poolsConfig(srv.URL, "1.35", cpNetwork, strings.NewReplacer(`scaling_mode = "automatic"`, `scaling_mode = "manual"`, "min_nodes    = 2\n", "", "max_nodes    = 6\n", "").Replace(auto(2, 6))),
				PlanOnly:    true,
				ExpectError: errRe("node_count is required"),
			},
		},
	})
}
