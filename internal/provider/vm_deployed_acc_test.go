package provider_test

import (
	"sync/atomic"
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/mock/vmapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// A day-2 change that fails has already replaced the requested spec the plain read returns. The plan must show the
// change again, and the next apply must send it again.
func TestAccVM_aFailedDay2ChangeShowsAgainInThePlan(t *testing.T) {
	srv, _ := newVMMock(t, vmapi.Options{})
	var failing atomic.Bool
	failing.Store(true)
	srv.FailUpdate = func(string) string {
		if failing.Load() {
			return "workflow failed"
		}
		return ""
	}
	withSG := vmConfig(srv.URL, `    security_group = "sg1"`, "")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkVMGone(srv),
		Steps: []resource.TestStep{
			{Config: vmConfig(srv.URL, "", "")},
			{Config: withSG, ExpectError: errRe(`VM update failed`)},
			// The platform holds the security group in the VM it returns, but it never deployed it.
			{Config: withSG, PlanOnly: true, ExpectNonEmptyPlan: true},
			{PreConfig: func() { failing.Store(false) }, Config: withSG,
				Check: resource.TestCheckResourceAttr(vmAddr, "spec.security_group", "sg1")},
			{Config: withSG, PlanOnly: true},
		},
	})
}

// The same for user data, which the provider otherwise keeps as configured.
func TestAccVM_aFailedUserDataChangeShowsAgainInThePlan(t *testing.T) {
	srv, _ := newVMMock(t, vmapi.Options{})
	var failing atomic.Bool
	failing.Store(true)
	srv.FailUpdate = func(string) string {
		if failing.Load() {
			return "workflow failed"
		}
		return ""
	}
	first := vmConfig(srv.URL, `    user_data = "#cloud-config\nhostname: a\n"`, "")
	second := vmConfig(srv.URL, `    user_data = "#cloud-config\nhostname: b\n"`, "")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkVMGone(srv),
		Steps: []resource.TestStep{
			{PreConfig: func() { failing.Store(false) }, Config: first},
			{PreConfig: func() { failing.Store(true) }, Config: second, ExpectError: errRe(`VM update failed`)},
			{Config: second, PlanOnly: true, ExpectNonEmptyPlan: true},
			{PreConfig: func() { failing.Store(false) }, Config: second},
			{Config: second, PlanOnly: true},
		},
	})
}

// A plain update still ends with an empty plan: the deployed spec is the requested one.
func TestAccVM_aGoodDay2ChangeLeavesAnEmptyPlan(t *testing.T) {
	srv, _ := newVMMock(t, vmapi.Options{})
	withSG := vmConfig(srv.URL, `    security_group = "sg1"`, "")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkVMGone(srv),
		Steps: []resource.TestStep{
			{Config: vmConfig(srv.URL, "", "")},
			{Config: withSG},
			{Config: withSG, PlanOnly: true},
		},
	})
}
