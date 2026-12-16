package provider_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/gpupaas-ai/gpupaas-go/mock/vmapi"
)

// A VM lives in a workspace, so <project>/<name> cannot find it. The import says so, instead of failing later with
// "Cannot import non-existent remote object". The full ID still imports.
func TestAccVM_importWithoutAWorkspaceIsAClearError(t *testing.T) {
	srv, _ := newVMMock(t, vmapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkVMGone(srv),
		Steps: []resource.TestStep{
			{Config: vmConfig(srv.URL, "", "")},
			{ResourceName: vmAddr, ImportState: true, ImportStateId: testProject + "/v1", ExpectError: errRe(`has no workspace`)},
			{ResourceName: vmAddr, ImportState: true, ImportStateId: testProject + "/" + vmWorkspace + "/v1", ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"spec.preset", "timeouts", "desired_action", "redeploy_trigger"}},
		},
	})
}
