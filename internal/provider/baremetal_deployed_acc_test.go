package provider_test

import (
	"sync/atomic"
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/mock/bmapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// A day-2 change that fails has already replaced the requested spec the plain read returns. The plan must show the
// change again, and the next apply must send it again.
func TestAccBareMetal_aFailedDay2ChangeShowsAgainInThePlan(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	var failing atomic.Bool
	failing.Store(true)
	srv.FailUpdate = func(string) string {
		if failing.Load() {
			return "workflow failed"
		}
		return ""
	}
	withSG := bmConfig(srv.URL, `    security_group = "sg1"`, "")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkBMGone(srv),
		Steps: []resource.TestStep{
			{Config: bmConfig(srv.URL, "", "")},
			{Config: withSG, ExpectError: errRe(`Bare metal update failed`)},
			// The platform holds the security group in the instance it returns, but it never deployed it.
			{Config: withSG, PlanOnly: true, ExpectNonEmptyPlan: true},
			{PreConfig: func() { failing.Store(false) }, Config: withSG,
				Check: resource.TestCheckResourceAttr(bmAddr, "spec.security_group", "sg1")},
			{Config: withSG, PlanOnly: true},
		},
	})
}

// The same for the public IP, which is a plain boolean in the state.
func TestAccBareMetal_aFailedPublicIPChangeShowsAgainInThePlan(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	var failing atomic.Bool
	srv.FailUpdate = func(string) string {
		if failing.Load() {
			return "workflow failed"
		}
		return ""
	}
	first := bmConfig(srv.URL, "", "")
	second := bmConfig(srv.URL, `    assign_public_ip = true`, "")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkBMGone(srv),
		Steps: []resource.TestStep{
			{Config: first},
			{PreConfig: func() { failing.Store(true) }, Config: second, ExpectError: errRe(`Bare metal update failed`)},
			{Config: second, PlanOnly: true, ExpectNonEmptyPlan: true},
			{PreConfig: func() { failing.Store(false) }, Config: second},
			{Config: second, PlanOnly: true},
		},
	})
}

// A plain update still ends with an empty plan: the deployed spec is the requested one.
func TestAccBareMetal_aGoodDay2ChangeLeavesAnEmptyPlan(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	withSG := bmConfig(srv.URL, `    security_group = "sg1"`, "")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkBMGone(srv),
		Steps: []resource.TestStep{
			{Config: bmConfig(srv.URL, "", "")},
			{Config: withSG},
			{Config: withSG, PlanOnly: true},
		},
	})
}
