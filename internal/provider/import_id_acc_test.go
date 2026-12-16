package provider_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	gpupaas "github.com/gpupaas-ai/gpupaas-go"
	"github.com/gpupaas-ai/gpupaas-go/mock/bmapi"
	"github.com/gpupaas-ai/gpupaas-go/mock/clusterapi"
	"github.com/gpupaas-ai/gpupaas-go/mock/vmapi"
)

var ignoreOnImport = []string{"spec.preset", "timeouts", "desired_action", "redeploy_trigger"}

// An ID with no workspace reaches only project-scoped objects. When the object lives in a workspace the import says
// so and shows the full form, instead of failing with "Cannot import non-existent remote object". The full ID still
// imports.
func TestAccVM_importWithoutAWorkspaceExplainsTheFullForm(t *testing.T) {
	srv, _ := newVMMock(t, vmapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkVMGone(srv),
		Steps: []resource.TestStep{
			{Config: vmConfig(srv.URL, "", "")},
			{ResourceName: vmAddr, ImportState: true, ImportStateId: testProject + "/v1", ExpectError: errRe(`No project-scoped VM named "v1"`)},
			{ResourceName: vmAddr, ImportState: true, ImportStateId: testProject + "/" + vmWorkspace + "/v1", ImportStateVerify: true, ImportStateVerifyIgnore: ignoreOnImport},
		},
	})
}

func TestAccBareMetal_importWithoutAWorkspaceExplainsTheFullForm(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkBMGone(srv),
		Steps: []resource.TestStep{
			{Config: bmConfig(srv.URL, "", "")},
			{ResourceName: bmAddr, ImportState: true, ImportStateId: testProject + "/b1", ExpectError: errRe(`No project-scoped bare metal instance named "b1"`)},
			{ResourceName: bmAddr, ImportState: true, ImportStateId: testProject + "/" + bmWorkspace + "/b1", ImportStateVerify: true, ImportStateVerifyIgnore: ignoreOnImport},
		},
	})
}

func TestAccMKSCluster_importWithoutAWorkspaceExplainsTheFullForm(t *testing.T) {
	srv, _ := newMKSMock(t, clusterapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkMKSGone(srv),
		Steps: []resource.TestStep{
			{Config: clusterConfig(srv.URL, "1.35", "", "")},
			{ResourceName: mksAddr, ImportState: true, ImportStateId: testProject + "/c1", ExpectError: errRe(`No project-scoped cluster named "c1"`)},
			{ResourceName: mksAddr, ImportState: true, ImportStateId: testProject + "/" + mksWorkspace + "/c1",
				ImportStateCheck: func(s []*terraform.InstanceState) error {
					if len(s) != 1 || s[0].ID != testProject+"/"+mksWorkspace+"/c1" {
						return fmt.Errorf("imported %v, want one cluster with ID %s/%s/c1", s, testProject, mksWorkspace)
					}
					return nil
				}},
		},
	})
}

// A VM that exists at project level is reached by the two-segment ID.
func TestAccVM_aProjectScopedVMImportsWithoutAWorkspace(t *testing.T) {
	srv, cs := newVMMock(t, vmapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkVMGone(srv),
		Steps: []resource.TestStep{
			{Config: vmConfig(srv.URL, "", "")},
			{
				PreConfig: func() {
					v, err := cs.V1alpha1().Workspaces(testProject).VMInstances(vmWorkspace).Get(context.Background(), "v1", gpupaas.GetOptions{})
					if err != nil {
						t.Fatal(err)
					}
					cp := *v
					p := &cp
					p.Metadata.Name, p.Metadata.Workspace = "pv", ""
					if _, err := cs.V1alpha1().VMInstances(testProject).Create(context.Background(), p, gpupaas.CreateOptions{}); err != nil {
						t.Fatal(err)
					}
				},
				ResourceName: vmAddr, ImportState: true, ImportStateId: testProject + "/pv",
				ImportStateCheck: func(s []*terraform.InstanceState) error {
					if len(s) != 1 || s[0].ID != testProject+"/pv" {
						return fmt.Errorf("imported %v, want one VM with ID %s/pv", s, testProject)
					}
					return nil
				},
			},
		},
	})
}
