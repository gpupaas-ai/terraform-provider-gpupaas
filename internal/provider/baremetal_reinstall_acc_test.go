package provider_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/mock/bmapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func countReinstalls(srv *bmapi.Server) int {
	n := 0
	for _, r := range srv.Requests() {
		if strings.HasPrefix(r, "POST ") && strings.Contains(strings.ReplaceAll(r, "%20", " "), "/action/Reinstall OS") {
			n++
		}
	}
	return n
}

// desired_action = "reinstall_os" reinstalls the OS in place from spec.image, once per change of the value.
func TestAccBareMetal_reinstallOSRunsInPlaceOnce(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	var before int
	reinstalled := func(want int) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			if n := countReinstalls(srv) - before; n != want {
				return fmt.Errorf("%d Reinstall OS calls, want %d (requests: %v)", n, want, srv.Requests())
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkBMGone(srv),
		Steps: []resource.TestStep{
			{Config: bmConfig(srv.URL, "", "")},
			{
				PreConfig: func() { before = countReinstalls(srv) },
				Config:    bmConfig(srv.URL, "", `  desired_action = "reinstall_os"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(bmAddr, "status.phase", "running"),
					resource.TestCheckResourceAttr(bmAddr, "status.action", "reinstallos"),
					reinstalled(1),
				),
			},
			{
				// The same configuration again does not reinstall a second time.
				PreConfig: func() { before = countReinstalls(srv) },
				Config:    bmConfig(srv.URL, "", `  desired_action = "reinstall_os"`),
				Check:     reinstalled(0),
			},
		},
	})
}

// There is nothing to reinstall on a machine that does not exist yet.
func TestAccBareMetal_reinstallOSIsRefusedOnCreate(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{{
			Config:      bmConfig(srv.URL, "", `  desired_action = "reinstall_os"`),
			PlanOnly:    true,
			ExpectError: errRe(`Nothing to reinstall`),
		}},
	})
}
