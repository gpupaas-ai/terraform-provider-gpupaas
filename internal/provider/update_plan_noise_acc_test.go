package provider_test

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/mock/bmapi"
	"github.com/gpupaas-ai/gpupaas-go/mock/clusterapi"
	"github.com/gpupaas-ai/gpupaas-go/mock/vmapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// The plan of an in-place edit must not list as "known after apply" a value the edit cannot change: the host a
// machine runs on, its private address, the version and nodes of a cluster whose tags are edited. These values are
// planned at their current value and the apply stores them as planned (so a late change on the platform cannot fail
// the apply as an inconsistent result); the next refresh shows what the platform holds.

// unknownPaths returns every attribute of addr that the plan marks unknown, as ".a.b" paths.
func unknownPaths(plan plancheck.CheckPlanRequest, addr string) (paths map[string]bool, found bool) {
	paths = map[string]bool{}
	for _, rc := range plan.Plan.ResourceChanges {
		if rc.Address != addr || rc.Change == nil {
			continue
		}
		found = true
		var walk func(v any, p string)
		walk = func(v any, p string) {
			switch x := v.(type) {
			case bool:
				if x {
					paths[p] = true
				}
			case map[string]any:
				for k, c := range x {
					walk(c, p+"."+k)
				}
			case []any:
				for i, c := range x {
					walk(c, fmt.Sprintf("%s[%d]", p, i))
				}
			}
		}
		walk(rc.Change.AfterUnknown, "")
	}
	return paths, found
}

// knownOnUpdate fails the plan when any of the listed attributes of addr is unknown.
type knownOnUpdate struct {
	addr  string
	paths []string
}

func (k knownOnUpdate) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	unknown, found := unknownPaths(req, k.addr)
	if !found {
		resp.Error = fmt.Errorf("%s is not in the plan", k.addr)
		return
	}
	var bad []string
	for _, p := range k.paths {
		if unknown[p] {
			bad = append(bad, p)
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		resp.Error = fmt.Errorf("%s plans %s as (known after apply), but the edit cannot change it", k.addr, strings.Join(bad, ", "))
	}
}

// unknownOnUpdate fails the plan when an attribute that the edit does change is not unknown.
type unknownOnUpdate struct{ addr, path string }

func (u unknownOnUpdate) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	unknown, found := unknownPaths(req, u.addr)
	if !found || !unknown[u.path] {
		resp.Error = fmt.Errorf("%s should plan %s as (known after apply)", u.addr, u.path)
	}
}

func planChecks(c ...plancheck.PlanCheck) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: c}
}

func TestAccUpdatePlanNoise_workspace(t *testing.T) {
	srv := newDevMock(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{Config: wsConfig(srv.URL, "one")},
			{Config: wsConfig(srv.URL, "two"), ConfigPlanChecks: planChecks(knownOnUpdate{wsAddr, []string{".metadata.workspace", ".metadata.description", ".metadata.display_name"}})},
		},
	})
}

func TestAccUpdatePlanNoise_bareMetal(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	stable := []string{".status.host_name", ".status.private_ip", ".status.user_name", ".status.phase", ".status.status", ".status.power_state"}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{Config: bmConfig(srv.URL, "", "")},
			{
				// An edit that leaves the public address alone keeps it too.
				Config:           bmConfig(srv.URL, `    security_group = "sg1"`, ""),
				ConfigPlanChecks: planChecks(knownOnUpdate{bmAddr, append([]string{".status.public_ip"}, stable...)}),
			},
			{
				// Enabling the public address changes it: it stays unknown, the rest does not.
				Config:           bmConfig(srv.URL, `    security_group = "sg1"`+"\n"+`    assign_public_ip = true`, ""),
				ConfigPlanChecks: planChecks(unknownOnUpdate{bmAddr, ".status.public_ip"}, knownOnUpdate{bmAddr, stable}),
			},
			{
				// A power action does change them: the machine will not be running when it is done.
				Config: bmConfig(srv.URL, `    security_group = "sg1"`+"\n"+`    assign_public_ip = true`, `  desired_action = "stop"`),
				ConfigPlanChecks: planChecks(unknownOnUpdate{bmAddr, ".status.phase"}, unknownOnUpdate{bmAddr, ".status.power_state"},
					knownOnUpdate{bmAddr, []string{".status.host_name", ".status.private_ip"}}),
			},
		},
	})
}

func TestAccUpdatePlanNoise_virtualMachine(t *testing.T) {
	srv, _ := newVMMock(t, vmapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{Config: vmConfig(srv.URL, "", "")},
			{
				Config: vmConfig(srv.URL, `    security_group = "sg1"`, ""),
				ConfigPlanChecks: planChecks(knownOnUpdate{vmAddr, []string{
					".status.instance_id", ".status.os_name", ".status.host_name", ".status.private_ip",
					".status.server_host", ".status.user_name", ".status.public_ip", ".status.phase", ".status.status", ".status.power_state",
				}}),
			},
		},
	})
}

func TestAccUpdatePlanNoise_clusterTagsOnly(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkMKSGone(srv),
		Steps: []resource.TestStep{
			{Config: poolsConfigWith(srv.URL, "1.35", cpNetwork, "", tagsSpec(`env = "dev"`), "")},
			{
				// Nothing deploys: the version, node count and nodes stay, and only the operation's own state is unknown.
				Config: poolsConfigWith(srv.URL, "1.35", cpNetwork, "", tagsSpec(`env = "prod"`), ""),
				ConfigPlanChecks: planChecks(knownOnUpdate{mksAddr, []string{
					".status.cluster_id", ".status.kubernetes_version", ".status.node_count", ".status.nodes",
					".status.available_kubernetes_versions", ".status.phase", ".status.status",
				}}),
			},
			{
				// A new version does deploy: those stay unknown.
				Config:           poolsConfigWith(srv.URL, "1.36", cpNetwork, "", tagsSpec(`env = "prod"`), ""),
				ConfigPlanChecks: planChecks(unknownOnUpdate{mksAddr, ".status.kubernetes_version"}, unknownOnUpdate{mksAddr, ".status.nodes"}),
			},
		},
	})
}
