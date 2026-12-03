package resources

import (
	"context"
	"encoding/json"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Removing a value from the configuration must clear it (RC-57827).
//
// description, labels and annotations are Optional+Computed, because the platform adds entries of its
// own (a compute_type label) and a plan that dropped them would show permanent drift. For such an
// attribute Terraform reads "not in the configuration" as "keep what is there", so deleting the lines
// from the configuration planned nothing.
//
// The provider therefore remembers, in private state, which of the three the configuration set at the
// last apply (metadataUserSet). When one of them is now missing from the configuration, the plan clears
// it: the description becomes null, labels and annotations become an empty map. Entries the platform
// added on its own are not the user's and stay: an update removes only the keys the user had set.
//
// A resource applied before this existed has no record, so removal starts working after one apply that
// has the attribute in the configuration. display_name is not covered: the platform fills it in.

// metadataUserSetKey is the private-state key of the record.
const metadataUserSetKey = "metadata_user_set"

// metadataUserSet says which metadata attributes the configuration set at the last apply.
type metadataUserSet struct {
	Description bool `json:"description,omitempty"`
	Labels      bool `json:"labels,omitempty"`
	Annotations bool `json:"annotations,omitempty"`
}

func (s metadataUserSet) any() bool { return s.Description || s.Labels || s.Annotations }

// privateReader and privateWriter are the two ways the framework hands out private state.
type privateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type privateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// readMetadataUserSet returns the record, or the zero value when there is none or it cannot be read.
func readMetadataUserSet(ctx context.Context, private privateReader) metadataUserSet {
	var set metadataUserSet
	if private == nil {
		return set
	}
	raw, diags := private.GetKey(ctx, metadataUserSetKey)
	if diags.HasError() || len(raw) == 0 {
		return set
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		return metadataUserSet{}
	}
	return set
}

// recordMetadataUserSet stores which of description, labels and annotations the configuration sets.
// Call it from Create and Update once the apply has worked.
func recordMetadataUserSet(ctx context.Context, config tfsdk.Config, private privateWriter) diag.Diagnostics {
	var diags diag.Diagnostics
	if private == nil {
		return diags
	}
	set := metadataUserSet{}
	md := path.Root("metadata")
	isSet := func(name string) bool {
		var v attr.Value
		if config.GetAttribute(ctx, md.AtName(name), &v).HasError() {
			return false
		}
		return !v.IsNull()
	}
	set.Description = isSet("description")
	set.Labels = isSet("labels")
	set.Annotations = isSet("annotations")
	raw, err := json.Marshal(set)
	if err != nil {
		return diags
	}
	diags.Append(private.SetKey(ctx, metadataUserSetKey, raw)...)
	return diags
}

// clearRemovedMetadata plans the removal of a description, labels or annotations the configuration set
// at the last apply and no longer has. Call it in ModifyPlan after keepStableOnUpdate (which keeps the
// description at its state value and would otherwise hide the removal).
func clearRemovedMetadata(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || len(resp.RequiresReplace) > 0 {
		return
	}
	set := readMetadataUserSet(ctx, req.Private)
	if !set.any() {
		return
	}
	md := path.Root("metadata")

	// removed reports whether the attribute is absent (known null) in the configuration while the state holds a value.
	removed := func(p path.Path) bool {
		var configured, prior attr.Value
		if req.Config.GetAttribute(ctx, p, &configured).HasError() || !configured.IsNull() {
			return false
		}
		if req.State.GetAttribute(ctx, p, &prior).HasError() || prior.IsNull() || prior.IsUnknown() {
			return false
		}
		switch v := prior.(type) {
		case types.String:
			return v.ValueString() != ""
		case types.Map:
			return len(v.Elements()) > 0
		}
		return false
	}

	if p := md.AtName("description"); set.Description && removed(p) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, p, types.StringNull())...)
	}
	for _, c := range []struct {
		name string
		on   bool
	}{{"labels", set.Labels}, {"annotations", set.Annotations}} {
		if p := md.AtName(c.name); c.on && removed(p) {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, p, types.MapValueMust(types.StringType, map[string]attr.Value{}))...)
		}
	}
}
