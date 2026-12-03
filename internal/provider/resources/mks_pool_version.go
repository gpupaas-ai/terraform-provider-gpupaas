package resources

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	gpupaas "github.com/gpupaas-ai/gpupaas-go"
	apiv1 "github.com/gpupaas-ai/gpupaas-go/apis/v1alpha1"
	typed "github.com/gpupaas-ai/gpupaas-go/clientset/typed/v1alpha1"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Kubernetes version per worker pool.
//
// Controllers of the RC-56185 line keep a version for the control plane and one for each worker pool. The control
// plane's is spec.kubernetes_version; a pool's is worker_pools[].kubernetes_version. The rules of the platform:
//
//   - a pool is never above the control plane and never more than three minor versions below it;
//   - a pool moves one minor version at a time and never down;
//   - a new pool is created at the control plane's version.
//
// Terraform keeps the two sides independent. A pool whose version is not configured stays where it is: the plan
// keeps the version in the state (matched by pool name) and the update sends it back, so raising
// spec.kubernetes_version upgrades the control plane only. To upgrade a pool, set its kubernetes_version.

// maxPoolSkew is how many minor versions a worker pool may trail the control plane.
const maxPoolSkew = 3

// minorOfVersion returns the minor version of "v1.36.4", "1.36.4" or "1.36".
func minorOfVersion(v string) (int, bool) {
	parts := strings.Split(trimV(v), ".")
	if len(parts) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(parts[1])
	return n, err == nil
}

// keepPoolVersions keeps, in the plan of an update, the version a worker pool holds in the state when the
// configuration leaves it out. The framework marks it unknown on every update; pools are matched by name, because a
// value kept by position would pass the version of one pool to another when the list changes order. A pool that is
// not in the state is new and stays unknown: the platform creates it at the control plane's version.
func keepPoolVersions(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	pools := path.Root("spec").AtName("worker_pools")
	var planned, prior types.List
	if resp.Plan.GetAttribute(ctx, pools, &planned).HasError() || planned.IsNull() || planned.IsUnknown() {
		return
	}
	if req.State.GetAttribute(ctx, pools, &prior).HasError() || prior.IsNull() || prior.IsUnknown() {
		return
	}
	held := map[string]attr.Value{}
	for _, e := range prior.Elements() {
		obj, ok := e.(types.Object)
		if !ok {
			continue
		}
		attrs := obj.Attributes()
		name, _ := attrs["name"].(types.String)
		v, has := attrs["kubernetes_version"]
		if has && !name.IsNull() && !name.IsUnknown() && !v.IsNull() && !v.IsUnknown() {
			held[name.ValueString()] = v
		}
	}
	for i, e := range planned.Elements() {
		obj, ok := e.(types.Object)
		if !ok {
			continue
		}
		attrs := obj.Attributes()
		if v, has := attrs["kubernetes_version"]; !has || !v.IsUnknown() {
			continue
		}
		name, _ := attrs["name"].(types.String)
		if name.IsNull() || name.IsUnknown() {
			continue
		}
		if v, found := held[name.ValueString()]; found {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, pools.AtListIndex(i).AtName("kubernetes_version"), v)...)
		}
	}
}

// keepPoolVersion is the state value of a pool's version after an apply or a read: the form the user wrote when
// the platform's version satisfies it ("1.36" for "v1.36.4"), the platform's version otherwise, null when the
// controller reports none (a controller without per-pool versions).
func keepPoolVersion(prior types.String, server string) types.String {
	if server == "" {
		return types.StringNull()
	}
	if set(prior) && sameK8sVersion(prior.ValueString(), server) {
		return prior
	}
	return types.StringValue(server)
}

// validateMKSPoolVersions checks the pool versions of the plan against the rules of the platform, so a wrong one
// fails at plan time. Only what the plan changes is judged: prior is nil on create.
func validateMKSPoolVersions(plan mksSpecModel, prior *mksSpecModel, diags *diag.Diagnostics) {
	cp := ""
	if set(plan.KubernetesVersion) {
		cp = plan.KubernetesVersion.ValueString()
	}
	cpMinor, cpKnown := minorOfVersion(cp)
	cpMoved := false
	held := map[string]mksWorkerPoolModel{}
	if prior != nil {
		for _, p := range prior.WorkerPools {
			if set(p.Name) {
				held[p.Name.ValueString()] = p
			}
		}
		cpMoved = cp != "" && set(prior.KubernetesVersion) && !sameK8sVersion(cp, prior.KubernetesVersion.ValueString())
	}
	for i, p := range plan.WorkerPools {
		if !set(p.Name) {
			continue
		}
		at := path.Root("spec").AtName("worker_pools").AtListIndex(i).AtName("kubernetes_version")
		name := p.Name.ValueString()
		old, existed := held[name]
		current := ""
		if existed && set(old.KubernetesVersion) {
			current = old.KubernetesVersion.ValueString()
		}
		configured := set(p.KubernetesVersion)
		target := current
		if configured {
			target = p.KubernetesVersion.ValueString()
		}
		changed := false
		switch {
		case !existed:
			changed = true
			if configured && cpKnown && !sameMinorVersion(target, cp) {
				diags.AddAttributeError(at, "A new pool is created at the control plane's version",
					fmt.Sprintf("Worker pool %q is new: it is created at the control plane's version (%s), not at %s. Leave kubernetes_version out, or upgrade the pool after it exists.", name, cp, target))
				continue
			}
		case configured && current != "" && !sameK8sVersion(target, current):
			changed = true
			sm, sOK := minorOfVersion(current)
			tm, tOK := minorOfVersion(target)
			switch {
			case !sOK || !tOK:
			case tm < sm:
				diags.AddAttributeError(at, "A pool is never downgraded",
					fmt.Sprintf("Worker pool %q runs %s; %s is lower. Kubernetes versions only go up.", name, current, target))
				continue
			case tm != sm+1:
				diags.AddAttributeError(at, "A pool is upgraded one minor version at a time",
					fmt.Sprintf("Worker pool %q runs %s; %s skips a minor version. Apply the next minor version first (%s).", name, current, target, nextMinor(current)))
				continue
			}
		}
		tm, tOK := minorOfVersion(target)
		if !tOK || !cpKnown {
			continue
		}
		if tm > cpMinor {
			diags.AddAttributeError(at, "A pool cannot be above the control plane",
				fmt.Sprintf("Worker pool %q would run %s, above the control plane's %s. Upgrade the control plane first.", name, target, cp))
			continue
		}
		if (changed || cpMoved) && cpMinor-tm > maxPoolSkew {
			diags.AddAttributeError(at, "The pool would trail the control plane by more than three minor versions",
				fmt.Sprintf("Worker pool %q would run %s while the control plane runs %s. Upgrade the pool first: set kubernetes_version on it.", name, target, cp))
		}
	}
}

// sameMinorVersion reports whether two versions share a minor version.
func sameMinorVersion(a, b string) bool {
	am, aOK := minorOfVersion(a)
	bm, bOK := minorOfVersion(b)
	return aOK && bOK && am == bm
}

// nextMinor names the minor version after v, for an error message.
func nextMinor(v string) string {
	if m, ok := minorOfVersion(v); ok {
		major := strings.SplitN(trimV(v), ".", 2)[0]
		return fmt.Sprintf("%s.%d", major, m+1)
	}
	return "the next one"
}

// poolVersionsMoved lists the worker pools an update moves to another version: name to the version it asks for.
func poolVersionsMoved(want, current apiv1.MKSClusterSpec) map[string]string {
	before := map[string]string{}
	for _, p := range current.WorkerPools {
		before[p.Name] = p.KubernetesVersion
	}
	moved := map[string]string{}
	for _, p := range want.WorkerPools {
		was, existed := before[p.Name]
		if existed && p.KubernetesVersion != "" && was != "" && !sameK8sVersion(p.KubernetesVersion, was) {
			moved[p.Name] = p.KubernetesVersion
		}
	}
	return moved
}

// maxStatusReadErrors bounds the failed reads of the status document while waiting for a pool upgrade.
const maxStatusReadErrors = 5

// waitForPoolVersions waits until every pool in want runs its version on every node. A pool-only upgrade leaves the
// cluster RUNNING, so the cluster status says nothing about it: the pool's status (not UPDATING) and the version
// each of its nodes reports do. A controller without the status route is not waited on.
func waitForPoolVersions(ctx context.Context, clusters typed.MKSClusterInterface, name string, want map[string]string) error {
	if len(want) == 0 {
		return nil
	}
	failures := 0
	last := ""
	for {
		view, err := clusters.Status(ctx, name)
		switch {
		case err == nil:
			failures = 0
			done, state := poolVersionsSettled(view, want)
			if done {
				return nil
			}
			last = state
		case isNoStatusRoute(err):
			return nil
		default:
			if failures++; failures >= maxStatusReadErrors {
				return fmt.Errorf("cannot read the status of cluster %q to confirm the pool upgrade: %w", name, err)
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for the pool upgrade of cluster %q: %w (%s)", name, ctx.Err(), last)
		case <-time.After(pollInterval):
		}
	}
}

// poolVersionsSettled reports whether the status shows each wanted pool at its version, not updating, with every node
// on it. The second result describes what is still moving, for a timeout message.
func poolVersionsSettled(view *apiv1.MKSClusterStatusView, want map[string]string) (bool, string) {
	pools := map[string]apiv1.MKSPoolStatus{}
	for _, p := range view.Spec.WorkerPools {
		pools[p.Name] = p
	}
	var waiting []string
	for name, version := range want {
		p, ok := pools[name]
		switch {
		case !ok:
			waiting = append(waiting, fmt.Sprintf("pool %s is not in the status yet", name))
			continue
		case strings.EqualFold(p.Status, "UPDATING") || (p.KubernetesVersion != "" && !sameK8sVersion(version, p.KubernetesVersion)):
			waiting = append(waiting, fmt.Sprintf("pool %s is %s at %s", name, strings.ToLower(p.Status), p.KubernetesVersion))
			continue
		}
		for _, n := range p.Nodes {
			if n.KubeVersion != "" && !sameK8sVersion(version, n.KubeVersion) {
				waiting = append(waiting, fmt.Sprintf("node %s of pool %s runs %s", n.Hostname, name, n.KubeVersion))
				break
			}
		}
	}
	return len(waiting) == 0, strings.Join(waiting, "; ")
}

// isNoStatusRoute reports whether the controller does not serve the status document.
func isNoStatusRoute(err error) bool {
	var api *gpupaas.APIError
	if errors.As(err, &api) {
		switch api.StatusCode {
		case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
			return true
		}
	}
	return false
}
