# The VPCs of the organization and the subnets inside them. The list is the same from every project.
data "gpupaas_vpcs" "all" {}

# A subnet belongs to one VPC, so a pool names both: pick the VPC, then a subnet of that same VPC.
locals {
  vpc    = data.gpupaas_vpcs.all.vpcs[0]
  subnet = local.vpc.subnets[0]
}

output "network" {
  value = {
    vpc    = local.vpc.name
    subnet = local.subnet.name
    cidr   = local.subnet.cidr
  }
}
