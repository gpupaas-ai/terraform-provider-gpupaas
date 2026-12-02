package resources

import (
	"context"
	"encoding/base64"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// base64Validator checks that a string attribute holds valid base64. The API takes some values (the cluster's
// extra cloud-init) already encoded and the provider sends them as written, so a plain script would reach the nodes
// undecoded. A value that is unknown at plan time is checked at apply time.
type base64Validator struct{ what string }

func (v base64Validator) Description(context.Context) string {
	return "value must be base64-encoded"
}

func (v base64Validator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v base64Validator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	if value == "" {
		return
	}
	if _, err := base64.StdEncoding.DecodeString(value); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Value is not base64-encoded",
			v.what+" must be base64-encoded: the API takes it encoded and the provider sends it as written. "+
				"Wrap the text in `base64encode()`, for example `base64encode(file(\"init.sh\"))`.")
	}
}
