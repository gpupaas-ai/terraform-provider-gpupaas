package resources

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// RC-57864: spec.extra_cloud_init holds base64, as the API takes it. A plain script is refused at plan time.
func TestBase64Validator(t *testing.T) {
	enc := base64.StdEncoding.EncodeToString([]byte("echo hello\n"))
	cases := []struct {
		name    string
		value   types.String
		wantErr bool
	}{
		{"encoded script", types.StringValue(enc), false},
		{"encoded with line breaks", types.StringValue(enc[:4] + "\n" + enc[4:]), false},
		{"empty", types.StringValue(""), false},
		{"null", types.StringNull(), false},
		{"unknown until apply", types.StringUnknown(), false},
		{"plain script", types.StringValue("echo hello"), true},
		{"cloud-config", types.StringValue("#cloud-config\nruncmd:\n  - echo hi\n"), true},
		{"wrong padding", types.StringValue("YWJj="), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := validator.StringRequest{Path: path.Root("extra_cloud_init"), ConfigValue: c.value}
			var resp validator.StringResponse
			base64Validator{what: "spec.extra_cloud_init"}.ValidateString(context.Background(), req, &resp)
			if got := resp.Diagnostics.HasError(); got != c.wantErr {
				t.Fatalf("error = %v, want %v (%v)", got, c.wantErr, resp.Diagnostics)
			}
		})
	}
}

// Bhargav (PaaS): the platform writes #!/bin/bash itself, so user data that starts with a shebang fails to execute.
func TestNoShebangValidator(t *testing.T) {
	enc := func(s string) types.String { return types.StringValue(base64.StdEncoding.EncodeToString([]byte(s))) }
	cases := []struct {
		name    string
		value   types.String
		wantErr bool
	}{
		{"commands only", enc("echo hello\n"), false},
		{"comment that is not a shebang", enc("# set up the node\necho hi\n"), false},
		{"shebang later in the file", enc("echo hi\n#!/bin/bash\n"), false},
		{"bash shebang", enc("#!/bin/bash\necho hi\n"), true},
		{"env shebang", enc("#!/usr/bin/env bash\necho hi\n"), true},
		{"blank lines before the shebang", enc("\n\n  #!/bin/sh\necho hi\n"), true},
		{"byte order mark before the shebang", enc("\ufeff#!/bin/bash\necho hi\n"), true},
		{"empty", types.StringValue(""), false},
		{"null", types.StringNull(), false},
		{"unknown until apply", types.StringUnknown(), false},
		{"not base64 is left to the base64 validator", types.StringValue("#!/bin/bash"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := validator.StringRequest{Path: path.Root("extra_cloud_init"), ConfigValue: c.value}
			var resp validator.StringResponse
			noShebangValidator{what: "spec.extra_cloud_init"}.ValidateString(context.Background(), req, &resp)
			if got := resp.Diagnostics.HasError(); got != c.wantErr {
				t.Fatalf("error = %v, want %v (%v)", got, c.wantErr, resp.Diagnostics)
			}
		})
	}
}
