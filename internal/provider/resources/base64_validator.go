package resources

import (
	"context"
	"encoding/base64"
	"strings"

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

// noShebangValidator rejects base64-encoded user data whose first line is a shebang (#!). The platform builds the
// node's user data itself: it writes #!/bin/bash, then the user's commands, then its own command. A shebang in the
// user's commands makes the user data fail to execute, so the value must be the commands only. A value that is not
// valid base64 is left to base64Validator.
type noShebangValidator struct{ what string }

func (v noShebangValidator) Description(context.Context) string {
	return "the decoded value must not start with a shebang (#!)"
}

func (v noShebangValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v noShebangValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || req.ConfigValue.ValueString() == "" {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(req.ConfigValue.ValueString())
	if err != nil {
		return
	}
	text := strings.TrimLeft(strings.TrimPrefix(string(raw), "\ufeff"), " \t\r\n")
	if strings.HasPrefix(text, "#!") {
		resp.Diagnostics.AddAttributeError(req.Path, "User data must not start with a shebang",
			v.what+" starts with a shebang line (#!). The platform writes #!/bin/bash itself and puts your commands and its own "+
				"command after it, so a shebang in your commands makes the user data fail to execute. Remove that line and keep "+
				"only the commands.")
	}
}
