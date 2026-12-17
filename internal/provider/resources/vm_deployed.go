package resources

import (
	"context"
	"time"

	apiv1 "github.com/gpupaas-ai/gpupaas-go/apis/v1alpha1"
	typed "github.com/gpupaas-ai/gpupaas-go/clientset/typed/v1alpha1"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// vmDeployedSettle bounds how long a successful update waits for the platform to report the new spec as deployed.
const vmDeployedSettle = 2 * time.Minute

// vmSpecDiffers reports whether the requested spec asks for something the deployed one does not have. Only the
// settings an update can change are compared; what the platform fills in (VM id, GPU model, network) is not.
func vmSpecDiffers(requested, deployed apiv1.VMInstanceSpec) bool {
	if requested.Image != deployed.Image || requested.SSHKey != deployed.SSHKey ||
		requested.SecurityGroup != deployed.SecurityGroup || requested.SharedStorage != deployed.SharedStorage ||
		requested.UserData != deployed.UserData || requested.AssignPublicIP != deployed.AssignPublicIP ||
		requested.CPUCount != deployed.CPUCount || requested.Memory != deployed.Memory || requested.GPUCount != deployed.GPUCount {
		return true
	}
	return requested.BootDiskSize != 0 && deployed.BootDiskSize != 0 && requested.BootDiskSize != deployed.BootDiskSize
}

// showDeployed sets an optional string to the deployed value when the state holds another one; an empty deployed
// value is null.
func showDeployed(dst *types.String, deployed string) {
	if dst.ValueString() != deployed {
		*dst = nullableString(deployed)
	}
}

// asDeployedVM returns the VM with the spec the platform last finished deploying, when that differs from the
// requested one, and whether it did. The VM resource holds the requested spec: a
// day-2 change that fails has already replaced it, so a plain read shows the change as if it had been applied and
// the plan against an unchanged configuration is empty. The deployed spec shows what is really there, so the plan
// shows the change again and an apply retries it. A platform that sends no deployed config, or a failed call,
// leaves the plain read as it is.
func asDeployedVM(ctx context.Context, machines typed.VMInstanceInterface, srv *apiv1.VMInstance) (*apiv1.VMInstance, bool) {
	dc, err := machines.DeployedConfig(ctx, srv.Metadata.Name)
	if err != nil || dc == nil || dc.Spec.Type == "" || !vmSpecDiffers(srv.Spec, dc.Spec) {
		return srv, false
	}
	out := *srv
	out.Spec.Image, out.Spec.SSHKey, out.Spec.SecurityGroup, out.Spec.SharedStorage = dc.Spec.Image, dc.Spec.SSHKey, dc.Spec.SecurityGroup, dc.Spec.SharedStorage
	out.Spec.UserData, out.Spec.AssignPublicIP = dc.Spec.UserData, dc.Spec.AssignPublicIP
	out.Spec.CPUCount, out.Spec.Memory, out.Spec.GPUCount = dc.Spec.CPUCount, dc.Spec.Memory, dc.Spec.GPUCount
	if dc.Spec.BootDiskSize != 0 {
		out.Spec.BootDiskSize = dc.Spec.BootDiskSize
	}
	return &out, true
}

// waitVMDeployed polls until the deployed spec equals the one just requested, for at most vmDeployedSettle. A run
// that finished can still be reported a moment later, and reading it too early would plan the change again. It gives
// up quietly: on a platform without a deployed config, on an error, or when the spec never arrives (a resize the
// platform does not apply), which the caller checks.
func waitVMDeployed(ctx context.Context, machines typed.VMInstanceInterface, name string, want *apiv1.VMInstance) {
	ctx, cancel := context.WithTimeout(ctx, vmDeployedSettle)
	defer cancel()
	for {
		dc, err := machines.DeployedConfig(ctx, name)
		if err != nil || dc == nil || dc.Spec.Type == "" || !vmSpecDiffers(want.Spec, dc.Spec) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pollInterval):
		}
	}
}
