package resources

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// keepStableOnUpdate stops the plan of an in-place update from marking values that cannot change
// as "known after apply".
//
// Any change to a resource (a day-2 edit such as the public IP of a machine) makes the framework
// mark every computed attribute without a plan modifier unknown. The plan then shows dozens of
// lines that are not changes: the creator, the description, the instance id. This keeps, at the
// value in the state, the creator, the display name and the description (when the configuration
// leaves the last two unset) and the attributes of status named in stableStatus.
//
// A description, display name, labels or annotations that are null in the state and not configured
// stay null.
//
// It leaves unknown what the platform may change: the rest of status, the modifier, and the
// labels and annotations, which the platform can add to. A plan that replaces the resource is left
// alone, and so is a value that is empty in the state, so that a stale empty value cannot make the
// apply return something the plan did not promise. A create is handled by keepNullOnCreate.
func keepStableOnUpdate(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, stableStatus ...string) {
	if req.Plan.Raw.IsNull() {
		return
	}
	if req.State.Raw.IsNull() {
		keepNullOnCreate(ctx, req, resp)
		return
	}
	if len(resp.RequiresReplace) > 0 {
		return
	}

	// keep sets the planned value of p from the state.
	keep := func(p path.Path, onlyIfNotConfigured bool) {
		var planned, prior, configured attr.Value
		if resp.Plan.GetAttribute(ctx, p, &planned).HasError() || !planned.IsUnknown() {
			return
		}
		if req.State.GetAttribute(ctx, p, &prior).HasError() || prior.IsNull() || prior.IsUnknown() {
			return
		}
		if s, ok := prior.(types.String); ok && s.ValueString() == "" {
			return
		}
		if onlyIfNotConfigured {
			if req.Config.GetAttribute(ctx, p, &configured).HasError() || !configured.IsNull() {
				return
			}
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, p, prior)...)
	}

	md := path.Root("metadata")
	keep(md.AtName("display_name"), true)
	keep(md.AtName("description"), true)
	keep(md.AtName("created_by"), false)

	// A metadata value that is null in the state and not configured stays null: nobody has set it,
	// and the apply stores the planned null (metadataFromServer), so it cannot come back as a value
	// the plan did not promise. This is the common case for a description, a display name, labels
	// and annotations. A labels map that has entries stays unknown, because the platform adds its own.
	for _, name := range plannedNullMetadata {
		p := md.AtName(name)
		var planned, prior, configured attr.Value
		if resp.Plan.GetAttribute(ctx, p, &planned).HasError() || !planned.IsUnknown() {
			continue
		}
		if req.State.GetAttribute(ctx, p, &prior).HasError() || !prior.IsNull() {
			continue
		}
		if req.Config.GetAttribute(ctx, p, &configured).HasError() || !configured.IsNull() {
			continue
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, p, prior)...)
	}

	if len(stableStatus) == 0 {
		return
	}
	stable := make(map[string]bool, len(stableStatus))
	for _, name := range stableStatus {
		stable[name] = true
	}
	// status is one computed object, unknown as a whole. Rebuild it from the state, with
	// everything but the stable attributes left unknown.
	var plannedStatus, priorStatus types.Object
	if resp.Plan.GetAttribute(ctx, path.Root("status"), &plannedStatus).HasError() || !plannedStatus.IsUnknown() {
		return
	}
	if req.State.GetAttribute(ctx, path.Root("status"), &priorStatus).HasError() || priorStatus.IsNull() || priorStatus.IsUnknown() {
		return
	}
	types_ := priorStatus.AttributeTypes(ctx)
	attrs := make(map[string]attr.Value, len(priorStatus.Attributes()))
	for name, v := range priorStatus.Attributes() {
		empty := false
		if s, ok := v.(types.String); ok && s.ValueString() == "" {
			empty = true
		}
		if stable[name] && !v.IsNull() && !v.IsUnknown() && !empty {
			attrs[name] = v
			continue
		}
		attrs[name] = unknownOf(types_[name])
	}
	next, diags := types.ObjectValue(types_, attrs)
	resp.Diagnostics.Append(diags...)
	if diags.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("status"), next)...)
}

// keepNullOnCreate is the create side of the same rule (RC-57967). A new resource plans every Optional+Computed
// metadata value the configuration leaves out as "(known after apply)": the description, display name, labels and
// annotations, which nobody set. They are noise in a day-0 plan. Plan them as null instead. The apply stores the
// planned null (keepPlannedNullMetadata), so it cannot return a value the plan did not promise, and the next
// refresh shows what the platform holds.
//
// created_by and modified_by stay unknown: the platform sets them on every create, and a planned null cannot
// become a value.
func keepNullOnCreate(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	md := path.Root("metadata")
	for _, name := range plannedNullMetadata {
		p := md.AtName(name)
		var planned, configured attr.Value
		if resp.Plan.GetAttribute(ctx, p, &planned).HasError() || !planned.IsUnknown() {
			continue
		}
		if req.Config.GetAttribute(ctx, p, &configured).HasError() || !configured.IsNull() {
			continue
		}
		switch planned.(type) {
		case types.String:
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, p, types.StringNull())...)
		case types.Map:
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, p, types.MapNull(types.StringType))...)
		}
	}
}

// keepPublicIPWhenUnchanged keeps status.public_ip at its state value when the edit does not touch
// spec.assign_public_ip: only that setting changes the public address. Call it after keepStableOnUpdate, which
// rebuilds status with the public address left unknown.
func keepPublicIPWhenUnchanged(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || len(resp.RequiresReplace) > 0 {
		return
	}
	ip := path.Root("spec").AtName("assign_public_ip")
	var planned, prior types.Bool
	if resp.Plan.GetAttribute(ctx, ip, &planned).HasError() || req.State.GetAttribute(ctx, ip, &prior).HasError() {
		return
	}
	if planned.IsUnknown() || prior.IsUnknown() || !planned.Equal(prior) {
		return
	}
	var status types.Object
	if resp.Plan.GetAttribute(ctx, path.Root("status"), &status).HasError() || status.IsUnknown() || status.IsNull() {
		return
	}
	p := path.Root("status").AtName("public_ip")
	var plannedIP, priorIP types.String
	if resp.Plan.GetAttribute(ctx, p, &plannedIP).HasError() || !plannedIP.IsUnknown() {
		return
	}
	if req.State.GetAttribute(ctx, p, &priorIP).HasError() || priorIP.IsUnknown() {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, p, priorIP)...)
}

// settledStatus are the status attributes of a machine or cluster that sits at "running": its phase, the raw status
// and the power state. An edit that starts no power action and no redeploy leaves a running resource running, because
// the apply waits until the platform reports it settled again.
var settledStatus = []string{"phase", "status", "power_state"}

// keepStatusWhenSettled plans the status attributes in names at their state value when the resource is running and
// the edit cannot change that: no replace, no change of desired_action (a power action) and no new redeploy_trigger.
// Without it every day-2 edit plans the phase, status and power state as "(known after apply)". A resource that is
// not running (failed, updating, stopped) keeps them unknown, because the apply may move it. Call it after
// keepStableOnUpdate, which rebuilds status. The apply side is keepPlannedStatusWhenSettled.
func keepStatusWhenSettled(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, names ...string) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || len(resp.RequiresReplace) > 0 {
		return
	}
	var phase types.String
	if req.State.GetAttribute(ctx, path.Root("status").AtName("phase"), &phase).HasError() || phase.IsNull() || phase.IsUnknown() || phase.ValueString() != "running" {
		return
	}
	// same reports whether a root attribute is planned at its state value; an attribute the resource lacks counts as the same.
	same := func(name string) bool {
		var planned, prior types.String
		if resp.Plan.GetAttribute(ctx, path.Root(name), &planned).HasError() || req.State.GetAttribute(ctx, path.Root(name), &prior).HasError() {
			return true
		}
		return !planned.IsUnknown() && planned.Equal(prior)
	}
	if !same("desired_action") || !same("redeploy_trigger") {
		return
	}
	var status types.Object
	if resp.Plan.GetAttribute(ctx, path.Root("status"), &status).HasError() || status.IsUnknown() || status.IsNull() {
		return
	}
	for _, name := range names {
		p := path.Root("status").AtName(name)
		var planned, prior attr.Value
		if resp.Plan.GetAttribute(ctx, p, &planned).HasError() || planned == nil || !planned.IsUnknown() {
			continue
		}
		if req.State.GetAttribute(ctx, p, &prior).HasError() || prior == nil || prior.IsNull() || prior.IsUnknown() {
			continue
		}
		if s, ok := prior.(types.String); ok && s.ValueString() == "" {
			continue
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, p, prior)...)
	}
}

// keepPlannedStatusWhenSettled is the apply side of keepStatusWhenSettled: call it at the end of Update. A status
// attribute the plan holds at a known value is stored as planned, so the apply cannot return a value the plan did
// not promise. After an error the state keeps what the platform reported, so a failed run does not read as running;
// the next refresh shows what the platform holds in either case.
func keepPlannedStatusWhenSettled(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, failed bool, names ...string) diag.Diagnostics {
	if failed {
		return nil
	}
	return keepPlannedStatus(ctx, plan, state, names...)
}

// keepPlannedStatus is the apply side of the status attributes keepStableOnUpdate and friends pin. Call it at the
// end of Update: a status attribute the plan holds at a known value is stored as planned, even when the platform
// has meanwhile reported another one, so the apply cannot return a value the plan did not promise (Terraform would
// fail it as an inconsistent result). The next refresh shows what the platform holds.
func keepPlannedStatus(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, names ...string) diag.Diagnostics {
	var diags diag.Diagnostics
	if state.Raw.IsNull() || plan.Raw.IsNull() {
		return diags
	}
	for _, name := range names {
		p := path.Root("status").AtName(name)
		var planned attr.Value
		if plan.GetAttribute(ctx, p, &planned).HasError() || planned == nil || planned.IsUnknown() {
			continue
		}
		diags.Append(state.SetAttribute(ctx, p, planned)...)
	}
	return diags
}

// unknownOf returns the unknown value of an attribute type.
func unknownOf(t attr.Type) attr.Value {
	switch tt := t.(type) {
	case types.ObjectType:
		return types.ObjectUnknown(tt.AttrTypes)
	case types.ListType:
		return types.ListUnknown(tt.ElemType)
	case types.MapType:
		return types.MapUnknown(tt.ElemType)
	case types.SetType:
		return types.SetUnknown(tt.ElemType)
	}
	switch t {
	case types.BoolType:
		return types.BoolUnknown()
	case types.Int64Type:
		return types.Int64Unknown()
	}
	return types.StringUnknown()
}

// vmStableStatus are the identity and placement attributes of a VM; an in-place update does not change them.
var vmStableStatus = []string{"instance_id", "os_name", "host_name", "private_ip", "server_host", "user_name"}

// bmStableStatus are the placement and login attributes of a bare-metal machine; a day-2 edit does not change them.
// The phase, status, reason, action and power state follow the operation and stay unknown.
var bmStableStatus = []string{"host_name", "private_ip", "user_name"}

// clusterStableStatus is the identifier of a cluster in the Kubernetes management plane.
var clusterStableStatus = []string{"cluster_id"}

// plannedNullMetadata are the metadata values keepStableOnUpdate keeps null in a plan.
var plannedNullMetadata = []string{"display_name", "description", "labels", "annotations", "workspace"}

// keepPlannedNullMetadata is the apply side of keepStableOnUpdate. Call it at the end of Update:
// a metadata value the plan holds as a known null is stored as null, even when the platform has
// meanwhile filled it in, so the apply cannot return a value the plan did not promise (Terraform
// would fail it as an inconsistent result). The next refresh shows what the platform holds.
//
// The planned values must be read from the raw plan: decodePlan turns every unknown into null, so
// a decoded model cannot tell a kept null from a value that is only known after apply.
func keepPlannedNullMetadata(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State) diag.Diagnostics {
	var diags diag.Diagnostics
	// A create that failed before the resource existed has no state: writing into it would create one.
	if state.Raw.IsNull() {
		return diags
	}
	for _, name := range plannedNullMetadata {
		p := path.Root("metadata").AtName(name)
		var planned attr.Value
		if plan.GetAttribute(ctx, p, &planned).HasError() || planned.IsUnknown() || !planned.IsNull() {
			continue
		}
		diags.Append(state.SetAttribute(ctx, p, planned)...)
	}
	return diags
}
