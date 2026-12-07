# A complete stack you can apply as it is: a workspace, an SSH key and a security group in it, and a virtual machine
# that uses them. Every name below is created here, so nothing has to exist beforehand except the VM SKU and a
# public key on your machine. Set GPUPAAS_ENDPOINT and GPUPAAS_API_KEY (or the provider arguments) first.
#
# Replace "vm-test" with a VM SKU of your controller, and the key path with your own public key.

terraform {
  required_providers {
    gpupaas = {
      source  = "gpupaas-ai/gpupaas"
      version = "~> 0.1"
    }
  }
}

provider "gpupaas" {}

# See what the SKU allows: images, sizes (presets), datacenters, boot disk range.
data "gpupaas_virtual_machine_sku" "small" {
  project = "system-catalog"
  name    = "vm-test"
}

resource "gpupaas_workspace" "team" {
  metadata = {
    name    = "team-a"
    project = "system-catalog"
  }
}

# The VM, the key and the group name the workspace through this resource, so Terraform creates the workspace
# first and deletes it last. Delete the VM before its workspace: a workspace that still holds instances cannot be deleted.
resource "gpupaas_ssh_key" "admin" {
  metadata = {
    name      = "admin-key"
    project   = "system-catalog"
    workspace = gpupaas_workspace.team.metadata.name
  }

  spec = {
    public_key = file("~/.ssh/id_ed25519.pub")
  }
}

resource "gpupaas_security_group" "web" {
  metadata = {
    name      = "web"
    project   = "system-catalog"
    workspace = gpupaas_workspace.team.metadata.name
  }

  spec = {
    rules = [
      { source_cidr = "0.0.0.0/0", application = "ssh", protocol = "tcp", action = "allow" },
      { source_cidr = "10.0.0.0/8", application = "https", application_port = "443", protocol = "tcp", action = "allow" },
    ]
  }
}

resource "gpupaas_virtual_machine" "demo" {
  metadata = {
    name      = "demo-vm"
    project   = "system-catalog"
    workspace = gpupaas_workspace.team.metadata.name
  }

  spec = {
    type           = data.gpupaas_virtual_machine_sku.small.name
    preset         = data.gpupaas_virtual_machine_sku.small.presets[0].name
    image          = data.gpupaas_virtual_machine_sku.small.default_image
    ssh_key        = gpupaas_ssh_key.admin.metadata.name
    security_group = gpupaas_security_group.web.metadata.name
    boot_disk_size = 25 # GB, within the SKU's range
  }
}

output "vm_address" {
  description = "Where to log in."
  value       = gpupaas_virtual_machine.demo.status.public_ip != null ? gpupaas_virtual_machine.demo.status.public_ip : gpupaas_virtual_machine.demo.status.private_ip
}

output "login_user" {
  value = gpupaas_virtual_machine.demo.status.user_name
}
