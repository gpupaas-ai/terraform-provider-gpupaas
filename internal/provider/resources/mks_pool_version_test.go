package resources

import (
	"strings"
	"testing"

	apiv1 "github.com/gpupaas-ai/gpupaas-go/apis/v1alpha1"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func poolOf(name, version string) mksWorkerPoolModel {
	v := types.StringNull()
	if version != "" {
		v = types.StringValue(version)
	}
	return mksWorkerPoolModel{Name: types.StringValue(name), KubernetesVersion: v}
}

func specOf(cluster string, pools ...mksWorkerPoolModel) mksSpecModel {
	v := types.StringNull()
	if cluster != "" {
		v = types.StringValue(cluster)
	}
	return mksSpecModel{KubernetesVersion: v, WorkerPools: pools}
}

func TestValidateMKSPoolVersions(t *testing.T) {
	cases := []struct {
		name  string
		plan  mksSpecModel
		prior *mksSpecModel
		want  string // a fragment of the error, "" for none
	}{
		{"a pool upgrades one minor version", specOf("v1.36.4", poolOf("a", "1.36")), ptr(specOf("v1.36.4", poolOf("a", "v1.35.4"))), ""},
		{"a pool skips a minor version", specOf("v1.37.4", poolOf("a", "1.37")), ptr(specOf("v1.37.4", poolOf("a", "v1.35.4"))), "one minor version at a time"},
		{"a pool goes down", specOf("v1.36.4", poolOf("a", "1.34")), ptr(specOf("v1.36.4", poolOf("a", "v1.35.4"))), "never downgraded"},
		{"a pool above the control plane", specOf("v1.35.4", poolOf("a", "1.36")), ptr(specOf("v1.35.4", poolOf("a", "v1.35.4"))), "above the control plane"},
		{"the same version again is no change", specOf("v1.36.4", poolOf("a", "v1.35.4")), ptr(specOf("v1.36.4", poolOf("a", "v1.35.4"))), ""},
		{"a new pool at the control plane's version", specOf("1.36", poolOf("a", "v1.36.4")), nil, ""},
		{"a new pool at another version", specOf("1.36", poolOf("a", "1.35")), nil, "created at the control plane's version"},
		{"a new pool without a version", specOf("1.36", poolOf("a", "")), nil, ""},
		// The control plane moves and leaves a pool four minor versions behind: refused.
		{"the control plane would leave a pool too far behind", specOf("v1.37.4", poolOf("a", "")), ptr(specOf("v1.36.4", poolOf("a", "v1.33.4"))), "more than three minor versions"},
		// Three behind is the limit and is allowed.
		{"the control plane may be three minor versions ahead", specOf("v1.36.4", poolOf("a", "")), ptr(specOf("v1.35.4", poolOf("a", "v1.33.4"))), ""},
		// A cluster that is already too far behind is not blocked by an unrelated edit.
		{"an unrelated edit of a lagging pool", specOf("v1.37.4", poolOf("a", "")), ptr(specOf("v1.37.4", poolOf("a", "v1.33.4"))), ""},
		{"a pool left out stays where it is", specOf("v1.37.4", poolOf("a", "")), ptr(specOf("v1.36.4", poolOf("a", "v1.36.4"))), ""},
		{"the cluster version is not known yet", specOf("", poolOf("a", "1.36")), ptr(specOf("v1.35.4", poolOf("a", "v1.35.4"))), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var diags diag.Diagnostics
			validateMKSPoolVersions(c.plan, c.prior, &diags)
			got := ""
			for _, d := range diags.Errors() {
				got += d.Summary() + ": " + d.Detail()
			}
			switch {
			case c.want == "" && got != "":
				t.Fatalf("unexpected error: %s", got)
			case c.want != "" && !strings.Contains(got, c.want):
				t.Fatalf("error %q does not contain %q", got, c.want)
			}
		})
	}
}

// An unchanged pool is sent back as the platform holds it, so a change of the cluster's version never moves it; a
// pool the user names another version for is moved.
func TestOverlayKeepsThePoolVersionUnlessAnotherIsConfigured(t *testing.T) {
	held := apiv1.MKSNodeGroup{Name: "a", KubernetesVersion: "v1.35.4", Scaling: &apiv1.MKSScaling{Mode: "manual", Count: 1}}
	in := func(version string) mksGroupInput {
		g := mksWorkerPoolModel{Name: types.StringValue("a"), NodeCount: types.Int64Value(1), KubernetesVersion: types.StringNull()}
		if version != "" {
			g.KubernetesVersion = types.StringValue(version)
		}
		return g.input()
	}
	for _, c := range []struct{ configured, want string }{
		{"", "v1.35.4"},        // not configured: stays pinned where it is
		{"1.35", "v1.35.4"},    // the short form of what it runs: no change
		{"v1.35.4", "v1.35.4"}, // the same
		{"1.36", "1.36"},       // another version: the pool's upgrade
	} {
		if got := overlayNodeGroup(held, in(c.configured), nil).KubernetesVersion; got != c.want {
			t.Errorf("configured %q: sent %q, want %q", c.configured, got, c.want)
		}
	}
	// A pool new to the platform has no version: the platform creates it at the control plane's.
	if got := overlayNodeGroup(apiv1.MKSNodeGroup{Name: "n"}, in(""), nil).KubernetesVersion; got != "" {
		t.Errorf("a new pool was sent version %q", got)
	}
}

func TestKeepPoolVersionKeepsTheFormTheUserWrote(t *testing.T) {
	if got := keepPoolVersion(types.StringValue("1.36"), "v1.36.4"); got.ValueString() != "1.36" {
		t.Errorf("short form: %q", got.ValueString())
	}
	if got := keepPoolVersion(types.StringValue("1.35"), "v1.36.4"); got.ValueString() != "v1.36.4" {
		t.Errorf("drift: %q", got.ValueString())
	}
	if got := keepPoolVersion(types.StringUnknown(), "v1.36.4"); got.ValueString() != "v1.36.4" {
		t.Errorf("unknown: %q", got.ValueString())
	}
	if got := keepPoolVersion(types.StringUnknown(), ""); !got.IsNull() {
		t.Errorf("a controller without per-pool versions must give null, got %v", got)
	}
}

func TestPoolVersionsSettled(t *testing.T) {
	view := func(status, version string, nodeVersions ...string) *apiv1.MKSClusterStatusView {
		p := apiv1.MKSPoolStatus{Name: "a", Status: status, KubernetesVersion: version}
		for _, v := range nodeVersions {
			p.Nodes = append(p.Nodes, apiv1.MKSNodeStatusView{Hostname: "n", KubeVersion: v})
		}
		return &apiv1.MKSClusterStatusView{Spec: apiv1.MKSStatusViewSpec{WorkerPools: []apiv1.MKSPoolStatus{p}}}
	}
	want := map[string]string{"a": "1.36"}
	for _, c := range []struct {
		name string
		view *apiv1.MKSClusterStatusView
		done bool
	}{
		{"settled", view("ACTIVE", "v1.36.4", "v1.36.4", "v1.36.4"), true},
		{"still updating", view("UPDATING", "v1.36.4", "v1.36.4"), false},
		{"a node still on the old version", view("ACTIVE", "v1.36.4", "v1.36.4", "v1.35.4"), false},
		{"the pool is not at the version yet", view("ACTIVE", "v1.35.4", "v1.35.4"), false},
		{"no nodes reported", view("ACTIVE", "v1.36.4"), true},
	} {
		if done, why := poolVersionsSettled(c.view, want); done != c.done {
			t.Errorf("%s: settled=%v (%s), want %v", c.name, done, why, c.done)
		}
	}
	if done, _ := poolVersionsSettled(&apiv1.MKSClusterStatusView{}, want); done {
		t.Error("a pool that is not in the status must not count as settled")
	}
}
