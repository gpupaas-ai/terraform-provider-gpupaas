package resources

import (
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// redeploy_trigger lets a user send the whole desired spec to the platform again, on purpose.
//
// The API stores the desired spec the moment it accepts an update, and a read returns that desired spec, not what
// is deployed. After a failed day-2 operation the state, the API and the configuration all agree, so the next plan
// says "No changes" and nothing is ever sent again (RC-57859). Changing redeploy_trigger is a plan difference that
// the user controls: the apply re-sends the full spec (the platform treats the repeated POST as a redeploy) and
// waits for it, whatever else did or did not change.
//
// The state keeps the previous value until the redeploy has finished, so a redeploy that fails shows up again in the
// next plan and a plain terraform apply retries it, like desired_action does.

// redeployRequested reports whether the plan asks for a redeploy: a value is set and differs from the state. Setting
// the attribute for the first time counts; removing it does not.
func redeployRequested(planned, prior types.String) bool {
	if planned.IsNull() || planned.IsUnknown() || planned.ValueString() == "" {
		return false
	}
	return planned.ValueString() != prior.ValueString()
}

// redeployTriggerAttribute is the schema of redeploy_trigger for a resource kind ("cluster", "VM", "bare-metal
// instance").
func redeployTriggerAttribute(kind string) schema.StringAttribute {
	return schema.StringAttribute{
		Optional: true,
		MarkdownDescription: "Forces the " + kind + " to be redeployed with the configuration as it is now. Set it, or change it, to any " +
			"string (a timestamp such as `2026-12-02T15:04:05Z` is the usual choice): the next apply sends the full configuration to the " +
			"platform again and waits for the run, even when nothing else changed. Use it after a failed day-2 operation: the platform keeps " +
			"the requested configuration, so the plan shows no changes although the " + kind + " is not what you asked for. " +
			"Changing the value again does it again; the same value does nothing. Removing the attribute does not redeploy. " +
			"Do not set it to a value that changes on every plan (such as `timestamp()`), which would redeploy on every apply, " +
			"and do not use it while an operation is still running. It has no effect on a create. " +
			"After a failed create that left the " + kind + " in the state as tainted, a plain apply destroys and creates it again; to retry in place instead, run `terraform untaint <address>`, then set or change this value and apply.",
	}
}
