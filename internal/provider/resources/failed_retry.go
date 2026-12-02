package resources

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// planRetryOfFailed makes a plan show an instance whose last deploy failed (RC-58017).
//
// A day-2 change that is cancelled or fails leaves the platform holding the requested spec, and the API returns that
// requested spec on every read (RC-57859). The state then equals the configuration, so the plan has no change and only
// the status outputs differ: nothing tells the user the machine is broken and nothing retries the change. When the
// refreshed state reads a failed phase, the plan marks the phase unknown, which makes it an in-place update, and warns.
// The apply sends the spec again (redeployFailed) and waits for the run, like a redeploy_trigger. Only a plan that has
// no other change gets this: a plan with a change already goes through the update. A plan that replaces or deletes the
// resource is left alone.
func planRetryOfFailed(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, kind string, failedPhases ...string) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() || len(resp.RequiresReplace) > 0 {
		return
	}
	phasePath := path.Root("status").AtName("phase")
	var prior, planned types.String
	if req.State.GetAttribute(ctx, phasePath, &prior).HasError() || prior.IsNull() || prior.IsUnknown() {
		return
	}
	failed := false
	for _, p := range failedPhases {
		if prior.ValueString() == p {
			failed = true
		}
	}
	if !failed {
		return
	}
	if resp.Plan.GetAttribute(ctx, phasePath, &planned).HasError() || planned.IsUnknown() {
		// The plan already changes the status: an update runs and resends the spec anyway.
		return
	}
	var plannedStatus types.Object
	if resp.Plan.GetAttribute(ctx, path.Root("status"), &plannedStatus).HasError() || plannedStatus.IsNull() || plannedStatus.IsUnknown() {
		return
	}
	// The whole status becomes unknown, as it does for any other update: the retry changes the phase, the status,
	// the reason and the action together, and the stable values are put back by keepStableOnUpdate, which runs after this.
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("status"), types.ObjectUnknown(plannedStatus.AttributeTypes(ctx)))...)
	resp.Diagnostics.AddWarning(fmt.Sprintf("The %s is failed", kind),
		fmt.Sprintf("The last change to this %s did not complete (status.phase is %q), although the platform holds the requested configuration. "+
			"Terraform plans an update that sends the configuration again and waits for it. Check the failure with the platform events first: "+
			"to leave the %s as it is, do not apply.", kind, prior.ValueString(), kind))
}

// redeployFailed reports that an update must send the spec even when it equals what the API holds, because the last
// run failed (see planRetryOfFailed).
func redeployFailed(phase string, failedPhases ...string) bool {
	for _, p := range failedPhases {
		if phase == p {
			return true
		}
	}
	return false
}
