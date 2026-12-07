package resources

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	apiv1 "github.com/gpupaas-ai/gpupaas-go/apis/v1alpha1"
	typed "github.com/gpupaas-ai/gpupaas-go/clientset/typed/v1alpha1"
)

// RC-58063: a failed run is reported with the status and the platform's own reason. The workflow errors and logs behind
// the instance are internal and never reach the user, even when the status carries a detail.
func TestFailureMessagesCarryTheStatusAndReasonOnly(t *testing.T) {
	const want = `Status "failed" after "update": Couldn't apply the configuration changes; this operation is temporarily unavailable.`
	const reason = "Couldn't apply the configuration changes; this operation is temporarily unavailable."
	const internal = "no healthy agents found. assigned agents: agent-a"
	ctx := context.Background()

	var d diag.Diagnostics
	(&bareMetalResource{}).addBareMetalFailure(ctx, &d, "Bare metal update failed", "p", "w", "b1", &typed.BareMetalFailedError{
		Name: "b1", Phase: "failed", Action: "update", Reason: reason,
		BareMetal: &apiv1.BareMetal{Status: apiv1.BareMetalStatus{ReasonDetail: internal}},
	})
	(&vmResource{}).addVMFailure(ctx, &d, "VM update failed", "p", "w", "v1", &typed.VMInstanceFailedError{
		Name: "v1", Phase: "failed", Action: "update", Reason: reason,
		VMInstance: &apiv1.VMInstance{Status: apiv1.VMInstanceStatus{ReasonDetail: internal}},
	})
	(&mksClusterResource{}).addMKSFailure(ctx, &d, "Cluster update failed", "p", "w", "c1", &typed.MKSClusterFailedError{
		Name: "c1", Phase: "failed", Action: "update", Reason: reason,
	})
	if len(d) != 3 {
		t.Fatalf("want 3 errors, got %d: %v", len(d), d)
	}
	for _, e := range d {
		if e.Detail() != want {
			t.Errorf("%s: detail = %q, want %q", e.Summary(), e.Detail(), want)
		}
		if strings.Contains(e.Detail(), "Workflow") || strings.Contains(e.Detail(), "agent") || strings.Contains(e.Detail(), "Log excerpt") {
			t.Errorf("%s: internal details reached the message: %q", e.Summary(), e.Detail())
		}
	}
}
