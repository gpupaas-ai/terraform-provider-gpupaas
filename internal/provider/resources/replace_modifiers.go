package resources

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
)

// replaceWhenChanged replaces the resource when a value the platform cannot change after create is edited. It is for
// values the API never returns (passwords, cloud-init): the state holds what was configured, so a null state means
// "unknown, for example after an import" and must not force a replacement; only a stored value that is edited does.
func replaceWhenChanged() planmodifier.String {
	const desc = "Replaces the resource when a value that was set is changed, because the platform cannot change it after create."
	return stringplanmodifier.RequiresReplaceIf(func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
		resp.RequiresReplace = !req.StateValue.IsNull() && !req.PlanValue.IsUnknown() && !req.PlanValue.Equal(req.StateValue)
	}, desc, desc)
}
