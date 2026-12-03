# See what the Kubernetes SKU allows first: versions, CNIs, SKUs, images, datacenters.
data "gpupaas_kubernetes_sku" "k8s" {
  project = "system-catalog"
  name    = "mks-oneclick-1"
}

# The workspace (team-a) and the SSH key (cluster-key) must exist: create them with the gpupaas_workspace and
# gpupaas_ssh_key resources, or in the console.

# A one-node cluster. The datacenter (location), SKU, image, network and a key or password are required;
# the CNI, blueprint and pod/service ranges come from the profile and show as computed attributes.
resource "gpupaas_kubernetes_cluster" "demo" {
  metadata = {
    name      = "demo-cluster"
    project   = "system-catalog"
    workspace = "team-a"
  }

  spec = {
    profile_name       = data.gpupaas_kubernetes_sku.k8s.name
    kubernetes_version = "1.36"       # the platform resolves the latest patch; change it to upgrade
    location           = "default-dc" # one of the profile's datacenters; all nodes are placed here

    control_plane = {
      node_count = 1              # 1, or 3 for high availability; fixed once the cluster exists
      sku_name   = "bmaas-test-1" # one of the profile's SKUs
      os_image   = "ubuntu-26"    # one of the profile's images
      ssh_key    = "cluster-key"  # the name of an SSH key resource; installed on every node of the cluster
      # user_password = var.node_password # the alternative to ssh_key; the platform never returns it

      # The network is fixed once the group exists. security_group is optional.
      network = { vpc = "vpc-a", subnet = "subnet-control", security_group = "control" }

      # Optional. Labels, annotations and taints of the control-plane nodes, as on a worker pool.
      # labels = { role = "control" }

      # Optional. Keep workloads off the control plane. The cluster then needs at least one worker pool.
      # dedicated = true

      # Optional. Extra arguments and volumes (YAML text) of the control-plane components.
      # component_overrides = {
      #   kube_apiserver = { extra_args = { audit-log-maxage = "7" } }
      # }
    }

    # Optional. Extra kubelet arguments for every node of the cluster.
    # kubelet = { extra_args = { maxpods = "100" } }

    # Add, remove or resize pools by editing this list. Pools are identified by name.
    # worker_pools = [
    #   {
    #     name        = "gpu-pool"
    #     node_count  = 2
    #     sku_name    = "bmaas-test-1"
    #     sku_type    = "BMAAS"
    #     os_image    = "ubuntu-26"
    #     network     = { vpc = "vpc-a", subnet = "subnet-gpu", security_group = "workers" }
    #     # Pools upgrade on their own: raising spec.kubernetes_version moves the control plane only. To upgrade this pool,
    #     # name the next minor version (never above the control plane, never more than three below it). Left out, it stays.
    #     kubernetes_version = "1.35"
    #     labels      = { team = "ml" }
    #     annotations = { owner = "ml-platform" }
    #     taints      = [{ key = "nvidia.com/gpu", value = "true", effect = "NoSchedule" }]
    #   },
    #   {
    #     # Between 1 and 5 nodes; node_count is the size the pool starts with.
    #     name              = "cpu-pool"
    #     scaling_mode      = "automatic"
    #     min_nodes         = 1
    #     max_nodes         = 5
    #     node_count        = 2
    #     sku_name          = "vm-small"
    #     sku_type          = "VMAAS"
    #     os_image          = "ubuntu-26"
    #     boot_disk_size_gb = 60 # virtual-machine pools only, fixed after creation
    #     network           = { vpc = "vpc-a", subnet = "subnet-cpu" }
    #   },
    # ]

    # Tags are edited in place, without redeploying the cluster; tags set elsewhere are left alone.
    tags = { team = "platform" }

    # Optional user data for every node of the cluster (one value for the whole cluster, sensitive). The API takes it
    # base64-encoded and the provider sends it as written, so encode it here. init.sh holds only the shell commands:
    # no "#!/bin/bash" line, the platform adds it, and one of your own makes the user data fail (the plan refuses it).
    # extra_cloud_init = base64encode(file("init.sh"))
  }

  # After a failed day-2 operation the plan can say "No changes", because the platform keeps the requested
  # configuration. To send it again, set this (or change it) to any new string and apply; the same value does nothing.
  # Do not use a value that changes on every plan, such as timestamp().
  # redeploy_trigger = "2026-12-02T15:04:05Z"

  timeouts = {
    create = "60m"
    delete = "30m"
  }
}

# Upgrading the cluster: control plane first, then each worker pool. Controllers that keep a version per pool
# upgrade the two independently. Always one minor version at a time, never a downgrade; a pool is never above
# the control plane. Read the targets from status.available_kubernetes_versions (output "upgrade_targets" below).
#
# 1. Control plane only: raise spec.kubernetes_version. The worker pools stay where they are.
#      spec = { kubernetes_version = "1.36", ... }                 # was "1.35"
#
# 2. One worker pool: set that pool's own kubernetes_version to the next minor version, to at most the
#    control plane's version. Other pools are not touched.
#      worker_pools = [{ name = "gpu-pool", kubernetes_version = "1.36", ... }]
#
# 3. The whole cluster in one apply: raise spec.kubernetes_version and set the same version on every pool.
#
# status.kubernetes_version shows what the control plane runs, and each worker_pools[].kubernetes_version
# shows what that pool runs.

output "kubernetes_version" {
  description = "Exact version the cluster runs."
  value       = gpupaas_kubernetes_cluster.demo.status.kubernetes_version
}

output "nodes" {
  value = gpupaas_kubernetes_cluster.demo.status.nodes
}

output "upgrade_targets" {
  description = "Versions the cluster can be upgraded to."
  value       = gpupaas_kubernetes_cluster.demo.status.available_kubernetes_versions
}

output "node_addresses" {
  description = "Private IP and role of every node (reported by controllers of release v3.1.41 and later)."
  value       = [for n in gpupaas_kubernetes_cluster.demo.status.nodes : "${n.hostname} ${n.private_ip} ${try(join(",", n.roles), "")}"]
}
