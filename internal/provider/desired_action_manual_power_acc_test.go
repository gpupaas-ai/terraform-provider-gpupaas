package provider_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/mock/bmapi"
	"github.com/gpupaas-ai/gpupaas-go/mock/vmapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// A power change made outside Terraform (the console) must survive an unrelated update: desired_action runs
// when its value changes, not on every apply. Run with TF_ACC=1.

func TestAccBareMetal_anUnrelatedUpdateDoesNotUndoAManualPowerChange(t *testing.T) {
	srv, cs := newBMMock(t, bmapi.Options{})
	with := func(labels, action string) string {
		cfg := bmConfig(srv.URL, "", `  desired_action = "`+action+`"`)
		return strings.Replace(cfg, `    workspace = "ws"`, "    workspace = \"ws\"\n    labels = { "+labels+" }", 1)
	}
	machines := cs.V1alpha1().Workspaces(testProject).BareMetals(bmWorkspace)
	power := func(verb string) func() {
		return func() {
			if _, err := machines.Action(context.Background(), "b1", verb, nil); err != nil {
				t.Fatalf("%s outside Terraform: %v", verb, err)
			}
		}
	}
	started := func() int { return countBM(srv, "/action/start") }
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkBMGone(srv),
		Steps: []resource.TestStep{
			// desired_action = start on a running machine: nothing to do.
			{Config: with(`a = "1"`, "start"), Check: resource.TestCheckResourceAttr(bmAddr, "status.power_state", "running")},
			// The machine is stopped in the console, then only a label changes.
			{
				PreConfig: power("stop"),
				Config:    with(`a = "2"`, "start"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(bmAddr, "status.power_state", "stopped"),
					func(_ *terraform.State) error {
						if n := started(); n != 0 {
							return fmt.Errorf("a label edit started the machine (%d start requests): %v", n, srv.Requests())
						}
						return nil
					},
				),
			},
			// A new value of desired_action does run: none, then start again.
			{Config: with(`a = "2"`, "none"), Check: resource.TestCheckResourceAttr(bmAddr, "status.power_state", "stopped")},
			{Config: with(`a = "2"`, "start"), Check: resource.TestCheckResourceAttr(bmAddr, "status.power_state", "running")},
		},
	})
}

func TestAccBareMetal_anUnrelatedUpdateDoesNotUndoAManualStart(t *testing.T) {
	srv, cs := newBMMock(t, bmapi.Options{})
	with := func(labels, action string) string {
		cfg := bmConfig(srv.URL, "", `  desired_action = "`+action+`"`)
		return strings.Replace(cfg, `    workspace = "ws"`, "    workspace = \"ws\"\n    labels = { "+labels+" }", 1)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkBMGone(srv),
		Steps: []resource.TestStep{
			{Config: with(`a = "1"`, "stop"), Check: resource.TestCheckResourceAttr(bmAddr, "status.power_state", "stopped")},
			{
				PreConfig: func() {
					if _, err := cs.V1alpha1().Workspaces(testProject).BareMetals(bmWorkspace).Action(context.Background(), "b1", "start", nil); err != nil {
						t.Fatalf("start outside Terraform: %v", err)
					}
				},
				Config: with(`a = "2"`, "stop"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(bmAddr, "status.power_state", "running"),
					func(_ *terraform.State) error {
						if n := countBM(srv, "/action/stop"); n != 1 {
							return fmt.Errorf("stop was requested %d times, want 1 (the create): %v", n, srv.Requests())
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccVM_anUnrelatedUpdateDoesNotUndoAManualPowerChange(t *testing.T) {
	srv, cs := newVMMock(t, vmapi.Options{})
	with := func(labels, action string) string {
		cfg := vmConfig(srv.URL, "", `  desired_action = "`+action+`"`)
		return strings.Replace(cfg, `    workspace = "ws"`, "    workspace = \"ws\"\n    labels = { "+labels+" }", 1)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkVMGone(srv),
		Steps: []resource.TestStep{
			{Config: with(`a = "1"`, "stop"), Check: resource.TestCheckResourceAttr(vmAddr, "status.power_state", "stopped")},
			// Started in the console, then only a label changes: it stays running.
			{
				PreConfig: func() {
					if _, err := cs.V1alpha1().Workspaces(testProject).VMInstances(vmWorkspace).Action(context.Background(), "v1", "start", nil); err != nil {
						t.Fatalf("start outside Terraform: %v", err)
					}
				},
				Config: with(`a = "2"`, "stop"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(vmAddr, "status.power_state", "running"),
					func(_ *terraform.State) error {
						if n := countVM(srv, "/action/stop"); n != 1 {
							return fmt.Errorf("stop was requested %d times, want 1 (the create): %v", n, srv.Requests())
						}
						return nil
					},
				),
			},
			// A new value does run: none, then stop again.
			{Config: with(`a = "2"`, "none"), Check: resource.TestCheckResourceAttr(vmAddr, "status.power_state", "running")},
			{Config: with(`a = "2"`, "stop"), Check: resource.TestCheckResourceAttr(vmAddr, "status.power_state", "stopped")},
		},
	})
}
