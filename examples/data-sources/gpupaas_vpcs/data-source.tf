# The VPCs of one datacenter and the subnets inside them. VPCs belong to a datacenter and the same name can
# differ between datacenters, so name the datacenter the machines will run in. Without it the platform answers
# for its default datacenter (default-dc).
data "gpupaas_vpcs" "lab" {
  datacenter = "my-datacenter"
}

# A subnet belongs to one VPC, so a pool names both: pick the VPC, then a subnet of that same VPC.
locals {
  vpc    = data.gpupaas_vpcs.lab.vpcs[0]
  subnet = local.vpc.subnets[0]
}

output "network" {
  value = {
    vpc    = local.vpc.name
    subnet = local.subnet.name
    cidr   = local.subnet.cidr
  }
}
