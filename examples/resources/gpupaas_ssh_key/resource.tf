# An SSH key in a workspace. Instances in that workspace name it with `ssh_key`. Changing the public
# key updates the key in place, also while instances use it.
resource "gpupaas_ssh_key" "admin" {
  metadata = {
    name      = "admin-key"
    project   = "system-catalog"
    workspace = "team-a"
  }

  spec = {
    public_key = file("~/.ssh/id_ed25519.pub")
  }
}
