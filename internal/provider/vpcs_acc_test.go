package provider_test

import (
	"regexp"
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/convert"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// gpupaas_vpcs lists the VPCs of the organization with their subnets nested inside. The mock answers the
// same list from every project, like a live controller.
func TestAccVpcsDataSource(t *testing.T) {
	srv := newDevMock(t)
	srv.SeedVpc("default", "192.168.29.0/24", convert.DevVpcSubnet{
		Name: "default", SubnetCIDR: "192.168.29.0/24", VlanID: "1004", IPAMEnabled: true,
		DHCPStartIP: "192.168.29.2", DHCPEndIP: "192.168.29.254",
	})
	srv.SeedVpc("second", "10.0.0.0/16",
		convert.DevVpcSubnet{Name: "default", SubnetCIDR: "10.0.1.0/24"},
		convert.DevVpcSubnet{Name: "other", SubnetCIDR: "10.0.2.0/24"})

	const addr = "data.gpupaas_vpcs.all"
	cfg := devConfig(srv.URL, `
data "gpupaas_vpcs" "all" {}
`)
	cfgProject := devConfig(srv.URL, `
data "gpupaas_vpcs" "all" {
  project = "some-other-project"
}
`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "project", "system-catalog"),
					resource.TestCheckResourceAttr(addr, "vpcs.#", "2"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.name", "default"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.cidr", "192.168.29.0/24"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.subnets.#", "1"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.subnets.0.name", "default"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.subnets.0.cidr", "192.168.29.0/24"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.subnets.0.vlan_id", "1004"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.subnets.0.ipam_enabled", "true"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.subnets.0.dhcp_start_ip", "192.168.29.2"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.subnets.0.dhcp_end_ip", "192.168.29.254"),
					resource.TestCheckResourceAttr(addr, "vpcs.1.name", "second"),
					resource.TestCheckResourceAttr(addr, "vpcs.1.subnets.#", "2"),
					// The same subnet name sits in two VPCs: it only means something together with its VPC.
					resource.TestCheckResourceAttr(addr, "vpcs.1.subnets.0.name", "default"),
					resource.TestCheckResourceAttr(addr, "vpcs.1.subnets.0.cidr", "10.0.1.0/24"),
				),
			},
			{
				// Another project returns the same VPCs: they belong to the organization.
				Config: cfgProject,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "project", "some-other-project"),
					resource.TestCheckResourceAttr(addr, "vpcs.#", "2"),
					resource.TestCheckResourceAttr(addr, "vpcs.1.name", "second"),
				),
			},
		},
	})
}

func TestAccVpcsDataSource_none(t *testing.T) {
	srv := newDevMock(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{{
			Config: devConfig(srv.URL, `data "gpupaas_vpcs" "all" {}`),
			Check:  resource.TestCheckResourceAttr("data.gpupaas_vpcs.all", "vpcs.#", "0"),
		}},
	})
}

// VPCs belong to a datacenter: the same name differs per datacenter, no datacenter means default-dc, a datacenter
// without onboarded VPCs is an empty list and an unknown datacenter is an error.
func TestAccVpcsDataSource_perDatacenter(t *testing.T) {
	srv := newDevMock(t)
	srv.SeedVpc("default", "192.168.29.0/24", convert.DevVpcSubnet{Name: "default", SubnetCIDR: "192.168.29.0/24", VlanID: "1004"})
	srv.SeedVpcIn("lab-dc", "vpc-1", "192.168.10.0/24", convert.DevVpcSubnet{Name: "subnet-1", SubnetCIDR: "192.168.10.0/24", VlanID: "10", IPAMEnabled: true})
	srv.SeedVpcIn("other-dc", "default", "10.10.0.0/16", convert.DevVpcSubnet{Name: "default", SubnetCIDR: "10.10.0.0/24", VlanID: "800"})
	srv.AddDatacenter("new-dc")

	const addr = "data.gpupaas_vpcs.d"
	cfg := func(body string) string {
		return devConfig(srv.URL, `data "gpupaas_vpcs" "d" {`+body+`}`)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: []resource.TestStep{
			{
				// no datacenter: the platform answers for default-dc
				Config: cfg(``),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(addr, "datacenter"),
					resource.TestCheckResourceAttr(addr, "vpcs.#", "1"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.name", "default"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.subnets.0.vlan_id", "1004"),
				),
			},
			{
				Config: cfg(`datacenter = "lab-dc"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "datacenter", "lab-dc"),
					resource.TestCheckResourceAttr(addr, "id", "system-catalog/vpcs/lab-dc"),
					resource.TestCheckResourceAttr(addr, "vpcs.#", "1"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.name", "vpc-1"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.cidr", "192.168.10.0/24"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.subnets.0.name", "subnet-1"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.subnets.0.ipam_enabled", "true"),
				),
			},
			{
				// the same name "default" holds other data in another datacenter
				Config: cfg(`datacenter = "other-dc"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "vpcs.0.name", "default"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.cidr", "10.10.0.0/16"),
					resource.TestCheckResourceAttr(addr, "vpcs.0.subnets.0.vlan_id", "800"),
				),
			},
			{
				Config: cfg(`datacenter = "new-dc"`),
				Check:  resource.TestCheckResourceAttr(addr, "vpcs.#", "0"),
			},
			{
				Config:      cfg(`datacenter = "no-such-dc"`),
				ExpectError: regexp.MustCompile(`datacenter not found`),
			},
		},
	})
}
