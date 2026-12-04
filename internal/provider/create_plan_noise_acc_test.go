package provider_test

import (
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/mock/bmapi"
	"github.com/gpupaas-ai/gpupaas-go/mock/clusterapi"
	"github.com/gpupaas-ai/gpupaas-go/mock/vmapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// RC-57967: the plan of a new resource must not list the metadata nobody set (description, display name, labels,
// annotations) as "(known after apply)". They are planned as null and stay null after the apply. created_by and
// modified_by are set by the platform on every create, so they stay unknown. The second plan is empty.

// noCreateNoise checks the plan of a create and the state that results.
func noCreateNoise(addr string) (resource.TestStep, []plancheck.PlanCheck) {
	var checks []plancheck.PlanCheck
	md := tfjsonpath.New("metadata")
	for _, name := range []string{"description", "display_name"} {
		checks = append(checks, plancheck.ExpectKnownValue(addr, md.AtMapKey(name), knownvalue.Null()))
	}
	for _, name := range []string{"labels", "annotations"} {
		checks = append(checks, plancheck.ExpectKnownValue(addr, md.AtMapKey(name), knownvalue.Null()))
	}
	for _, name := range []string{"created_by", "modified_by"} {
		checks = append(checks, plancheck.ExpectUnknownValue(addr, md.AtMapKey(name)))
	}
	return resource.TestStep{
		ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: checks},
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckNoResourceAttr(addr, "metadata.description"),
			resource.TestCheckNoResourceAttr(addr, "metadata.display_name"),
		),
	}, checks
}

func TestAccCreatePlanHidesUnsetMetadata_workspace(t *testing.T) {
	srv := newDevMock(t)
	step, _ := noCreateNoise(wsAddr)
	step.Config = wsMetaConfig(srv.URL, "")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			step,
			{Config: step.Config, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		},
	})
}

func TestAccCreatePlanHidesUnsetMetadata_bareMetal(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	step, _ := noCreateNoise(bmAddr)
	step.Config = bmConfig(srv.URL, "", "")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			step,
			{Config: step.Config, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		},
	})
}

func TestAccCreatePlanHidesUnsetMetadata_virtualMachine(t *testing.T) {
	srv, _ := newVMMock(t, vmapi.Options{})
	step, _ := noCreateNoise(vmAddr)
	step.Config = vmConfig(srv.URL, "", "")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			step,
			{Config: step.Config, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		},
	})
}

func TestAccCreatePlanHidesUnsetMetadata_cluster(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{})
	step, _ := noCreateNoise(mksAddr)
	step.Config = poolsConfigWith(srv.URL, "1.35", cpNetwork, "", "", "")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkMKSGone(srv),
		Steps: []resource.TestStep{
			step,
			{Config: step.Config, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		},
	})
}
