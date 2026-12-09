package provider_test

import (
	"strings"
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/mock/bmapi"
	"github.com/gpupaas-ai/gpupaas-go/mock/vmapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// RC-58266: `destroy` plans every resource in the configuration, also one that is not in state. A VM or bare-metal
// instance that has no SSH key yet must not block the destroy of the resources that are in state.
func TestAccVM_destroyIgnoresAnUnlistedVMWithoutSSHKey(t *testing.T) {
	srv, _ := newVMMock(t, vmapi.Options{})
	inState := vmConfig(srv.URL, "", "")
	notInState := strings.Replace(vmResource("b", "v2", "", ""), `ssh_key = "mine"`, "", 1)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkVMGone(srv),
		Steps: []resource.TestStep{
			{Config: inState},
			{Config: inState + notInState, Destroy: true},
		},
	})
}

func TestAccBareMetal_destroyIgnoresAnUnlistedInstanceWithoutSSHKey(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	inState := bmConfig(srv.URL, "", "")
	notInState := strings.Replace(bmResource("c", "b2", "", ""), `ssh_key = "mine"`, "", 1)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{Config: inState},
			{Config: inState + notInState, Destroy: true},
		},
	})
}

// Without an SSH key the create is refused before the API is called, so nothing is left behind.
func TestAccVM_createWithoutSSHKeyIsRefusedBeforeTheAPI(t *testing.T) {
	srv, _ := newVMMock(t, vmapi.Options{})
	cfg := strings.Replace(vmConfig(srv.URL, "", ""), `ssh_key = "mine"`, "", 1)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps:                    []resource.TestStep{{Config: cfg, ExpectError: errRe(`Missing authentication method`)}},
	})
	if n := countVM(srv, "POST "); n != 0 {
		t.Fatalf("a VM was created without an SSH key: %v", srv.Requests())
	}
}

func TestAccBareMetal_createWithoutSSHKeyIsRefusedBeforeTheAPI(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	cfg := strings.Replace(bmConfig(srv.URL, "", ""), `ssh_key = "mine"`, "", 1)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps:                    []resource.TestStep{{Config: cfg, ExpectError: errRe(`Missing authentication method`)}},
	})
	if n := countBM(srv, "POST "); n != 0 {
		t.Fatalf("a bare-metal instance was created without an SSH key: %v", srv.Requests())
	}
}
