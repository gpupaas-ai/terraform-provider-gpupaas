package resources

import (
	"reflect"
	"testing"

	apiv1 "github.com/gpupaas-ai/gpupaas-go/apis/v1alpha1"
)

func specAt(cp string, blueprintVersion string, pools ...apiv1.MKSNodeGroup) apiv1.MKSClusterSpec {
	return apiv1.MKSClusterSpec{KubernetesVersion: cp, Blueprint: &apiv1.MKSBlueprint{Name: "minimal", Version: blueprintVersion}, WorkerPools: pools}
}

func nodePool(name, version string) apiv1.MKSNodeGroup {
	return apiv1.MKSNodeGroup{Name: name, KubernetesVersion: version}
}

func TestClusterUpgrades(t *testing.T) {
	cp, np := apiv1.MKSUpgradeScopeControlPlane, apiv1.MKSUpgradeScopeNodePools
	cases := []struct {
		name       string
		want, have apiv1.MKSClusterSpec
		out        []apiv1.MKSUpgradeRequest
	}{
		{"nothing changed", specAt("v1.35.4", "3.1.11", nodePool("a", "v1.35.4")), specAt("v1.35.4", "3.1.11", nodePool("a", "v1.35.4")), nil},
		{"short version of the same minor", specAt("1.35", "3.1.11"), specAt("v1.35.4", "3.1.11"), nil},
		{"control plane only", specAt("1.36", "3.1.11", nodePool("a", "v1.35.4")), specAt("v1.35.4", "3.1.11", nodePool("a", "v1.35.4")),
			[]apiv1.MKSUpgradeRequest{{K8sVersion: "1.36", Scope: cp}}},
		{"blueprint only is sent without a version", specAt("v1.35.4", "3.1.12"), specAt("v1.35.4", "3.1.11"),
			[]apiv1.MKSUpgradeRequest{{Blueprint: "minimal", BlueprintVersion: "3.1.12"}}},
		{"control plane and blueprint in one request", specAt("1.36", "3.1.12"), specAt("v1.35.4", "3.1.11"),
			[]apiv1.MKSUpgradeRequest{{K8sVersion: "1.36", Scope: cp, Blueprint: "minimal", BlueprintVersion: "3.1.12"}}},
		{"one pool", specAt("v1.36.4", "3.1.11", nodePool("a", "1.36"), nodePool("b", "v1.35.4")), specAt("v1.36.4", "3.1.11", nodePool("a", "v1.35.4"), nodePool("b", "v1.35.4")),
			[]apiv1.MKSUpgradeRequest{{K8sVersion: "1.36", Scope: np, NodePools: []string{"a"}}}},
		{"whole cluster: control plane first, then the pools together",
			specAt("1.37", "3.1.11", nodePool("b", "1.37"), nodePool("a", "1.37")), specAt("v1.36.4", "3.1.11", nodePool("a", "v1.36.4"), nodePool("b", "v1.36.4")),
			[]apiv1.MKSUpgradeRequest{{K8sVersion: "1.37", Scope: cp}, {K8sVersion: "1.37", Scope: np, NodePools: []string{"a", "b"}}}},
		{"a pool added with a version is a create, not an upgrade", specAt("v1.36.4", "3.1.11", nodePool("new", "1.36")), specAt("v1.36.4", "3.1.11"), nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := clusterUpgrades(c.want, c.have); !reflect.DeepEqual(got, c.out) {
				t.Fatalf("clusterUpgrades = %+v, want %+v", got, c.out)
			}
		})
	}
}
