package resources

import (
	"context"
	"time"

	apiv1 "github.com/gpupaas-ai/gpupaas-go/apis/v1alpha1"
	typed "github.com/gpupaas-ai/gpupaas-go/clientset/typed/v1alpha1"
)

// bareMetalDeployedSettle bounds how long a successful update waits for the platform to report the new spec as deployed.
const bareMetalDeployedSettle = 2 * time.Minute

// bareMetalSpecDiffers reports whether the requested spec asks for something the deployed one does not have. Only the
// settings an update can change are compared; what the platform fills in (compute instance id, GPU name, network) is not.
func bareMetalSpecDiffers(requested, deployed apiv1.BareMetalSpec) bool {
	if requested.Image != deployed.Image || requested.SSHKey != deployed.SSHKey ||
		requested.SecurityGroup != deployed.SecurityGroup || requested.HSSStorage != deployed.HSSStorage ||
		requested.ObjectStorage != deployed.ObjectStorage || requested.UserData != deployed.UserData ||
		requested.AssignPublicIP != deployed.AssignPublicIP {
		return true
	}
	return requested.ContractTerm != 0 && deployed.ContractTerm != 0 && requested.ContractTerm != deployed.ContractTerm
}

// asDeployedBareMetal returns the instance with the spec the platform last finished deploying, when that differs from
// the requested one, and whether it did. The instance holds the requested spec: a day-2 change that fails has already
// replaced it, so a plain read shows the change as if it had been applied and the plan against an unchanged
// configuration is empty. The deployed spec shows what is really there, so the plan shows the change again and an
// apply retries it. A platform that sends no deployed config, or a failed call, leaves the plain read as it is.
func asDeployedBareMetal(ctx context.Context, machines typed.BareMetalInterface, srv *apiv1.BareMetal) (*apiv1.BareMetal, bool) {
	dc, err := machines.DeployedConfig(ctx, srv.Metadata.Name)
	if err != nil || dc == nil || dc.Spec.Type == "" || !bareMetalSpecDiffers(srv.Spec, dc.Spec) {
		return srv, false
	}
	out := *srv
	out.Spec.Image, out.Spec.SSHKey, out.Spec.SecurityGroup = dc.Spec.Image, dc.Spec.SSHKey, dc.Spec.SecurityGroup
	out.Spec.HSSStorage, out.Spec.ObjectStorage = dc.Spec.HSSStorage, dc.Spec.ObjectStorage
	out.Spec.UserData, out.Spec.AssignPublicIP = dc.Spec.UserData, dc.Spec.AssignPublicIP
	if dc.Spec.ContractTerm != 0 {
		out.Spec.ContractTerm = dc.Spec.ContractTerm
	}
	return &out, true
}

// showDeployedBareMetal puts what is deployed into the model where the conversion would keep a configured value
// (it does so when the platform reports none, and always for the user data).
func showDeployedBareMetal(m *bareMetalSpecModel, deployed apiv1.BareMetalSpec) {
	showDeployed(&m.SecurityGroup, deployed.SecurityGroup)
	showDeployed(&m.HSSStorage, deployed.HSSStorage)
	showDeployed(&m.ObjectStorage, deployed.ObjectStorage)
	showDeployed(&m.SSHKey, deployed.SSHKey)
	showDeployed(&m.UserData, deployed.UserData)
}

// waitBareMetalDeployed polls until the deployed spec equals the one just requested, for at most
// bareMetalDeployedSettle. A run that finished can still be reported a moment later, and reading it too early would
// plan the change again. It gives up quietly: on a platform without a deployed config, on an error, or when the time
// is up.
func waitBareMetalDeployed(ctx context.Context, machines typed.BareMetalInterface, name string, want *apiv1.BareMetal) {
	ctx, cancel := context.WithTimeout(ctx, bareMetalDeployedSettle)
	defer cancel()
	for {
		dc, err := machines.DeployedConfig(ctx, name)
		if err != nil || dc == nil || dc.Spec.Type == "" || !bareMetalSpecDiffers(want.Spec, dc.Spec) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pollInterval):
		}
	}
}
