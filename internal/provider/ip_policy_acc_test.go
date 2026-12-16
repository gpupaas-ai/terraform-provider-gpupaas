package provider_test

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/gpupaas-ai/gpupaas-go/mock/bmapi"
)

// A SKU that never assigns a public IP refuses assign_public_ip = true at plan time. The refusal leaves nothing
// behind: leaving the attribute out, or setting it to false, creates the machine and every later plan is empty.
func TestAccBareMetal_publicIPAgainstADisabledSKULeavesNoDiff(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	noip := func(extra string) string {
		return strings.Replace(bmConfig(srv.URL, extra, ""), `type    = "bm-l40s"`, `type    = "bm-noip"`, 1)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkBMGone(srv),
		Steps: []resource.TestStep{
			{Config: noip("    assign_public_ip = true"), PlanOnly: true, ExpectError: errRe(`does not assign public IPs`)},
			{Config: noip(""), Check: resource.TestCheckResourceAttr(bmAddr, "spec.assign_public_ip", "false")},
			{Config: noip(""), PlanOnly: true},
			{Config: noip("    assign_public_ip = false"), PlanOnly: true},
			{Config: noip("    assign_public_ip = true"), PlanOnly: true, ExpectError: errRe(`does not assign public IPs`)},
		},
	})
}

// A SKU that always assigns a public IP refuses assign_public_ip = false, on create and on a running machine: the
// platform keeps the address, so the value would differ from the refreshed true on every plan. Leaving it out or
// setting true is fine and leaves no diff.
func TestAccBareMetal_publicIPOffAgainstAnEnabledSKUIsRefusedAtPlan(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	always := func(extra string) string {
		return strings.Replace(bmConfig(srv.URL, extra, ""), `type    = "bm-l40s"`, `type    = "bm-ip-always"`, 1)
	}
	const refused = `always assigns a public IP`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkBMGone(srv),
		Steps: []resource.TestStep{
			// create: false is refused before anything is built
			{Config: always("    assign_public_ip = false"), PlanOnly: true, ExpectError: errRe(refused)},
			// true creates, and the next plan is empty
			{Config: always("    assign_public_ip = true"), Check: resource.TestCheckResourceAttr(bmAddr, "spec.assign_public_ip", "true")},
			{Config: always("    assign_public_ip = true"), PlanOnly: true},
			// update on the running machine: false is refused, nothing is applied
			{Config: always("    assign_public_ip = false"), PlanOnly: true, ExpectError: errRe(refused)},
			// leaving it out keeps the machine as it is
			{Config: always(""), PlanOnly: true},
		},
	})
}
