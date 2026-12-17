package resources

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	gpupaas "github.com/gpupaas-ai/gpupaas-go"
	apiv1 "github.com/gpupaas-ai/gpupaas-go/apis/v1alpha1"
	typed "github.com/gpupaas-ai/gpupaas-go/clientset/typed/v1alpha1"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/gpupaas-ai/terraform-provider-gpupaas/internal/client"
)

var (
	_ resource.Resource                = (*mksClusterResource)(nil)
	_ resource.ResourceWithConfigure   = (*mksClusterResource)(nil)
	_ resource.ResourceWithImportState = (*mksClusterResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*mksClusterResource)(nil)
)

// Default time limits. A one-node cluster on bare metal comes up in 15-25 minutes; upgrades
// roll every node, so updates get as long as creation.
const (
	defaultMKSCreateTimeout = 60 * time.Minute
	defaultMKSUpdateTimeout = 60 * time.Minute
	defaultMKSDeleteTimeout = 30 * time.Minute
)

// mksStableRunning is how many consecutive polls must show the cluster RUNNING with the
// requested spec before an update counts as finished. The platform can report RUNNING, flip to
// UPDATING and come back while it finishes a write.
const mksStableRunning = 3

// NewMKSClusterResource constructs the gpupaas_kubernetes_cluster resource.
func NewMKSClusterResource() resource.Resource { return &mksClusterResource{} }

type mksClusterResource struct{ pd *client.ProviderData }

func (r *mksClusterResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_kubernetes_cluster"
}

func (r *mksClusterResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	md := MetadataResourceAttribute(true, true)
	for _, k := range []string{"name", "project", "workspace"} {
		sa := md.Attributes[k].(schema.StringAttribute)
		sa.PlanModifiers = append(sa.PlanModifiers, stringplanmodifier.RequiresReplace())
		md.Attributes[k] = sa
	}
	useState := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	groupAttrs := func(isControlPlane bool) map[string]schema.Attribute {
		attrs := map[string]schema.Attribute{
			"datacenter": schema.StringAttribute{Optional: true, MarkdownDescription: "Datacenter of the nodes. Nodes are always placed in the cluster's `spec.location`, so leave this out (or set it equal to `spec.location`): a per-pool datacenter is not supported."},
			"os_image":   schema.StringAttribute{Required: true, MarkdownDescription: "Operating system image, one of the profile's images. The platform cannot change it on a group that exists, so changing it replaces the whole cluster (the control plane and every pool)."},
			"sku_name":   schema.StringAttribute{Required: true, MarkdownDescription: "Compute SKU for the nodes (a bare-metal or VM profile name), one of the profile's SKUs. The GPU model and the GPU count per node come from the SKU (for a VM SKU from the preset whose name is the `sku_name`); a pool cannot choose them. Changing it replaces the whole cluster."},
			"sku_type":   schema.StringAttribute{Optional: true, MarkdownDescription: "`BMAAS` (bare metal) or `VMAAS` (virtual machines). The platform stamps it from the SKU. Changing it replaces the whole cluster."},
			"network": schema.SingleNestedAttribute{
				Required: true,
				MarkdownDescription: "VPC, subnet and security group of the nodes. `vpc` and `subnet` are required for every group. " +
					"Changing `vpc` or `subnet` replaces the whole cluster (the nodes are already placed); the `security_group` cannot change once the pool exists.",
				Attributes: map[string]schema.Attribute{
					"vpc":            schema.StringAttribute{Required: true, MarkdownDescription: "Name of the VPC."},
					"subnet":         schema.StringAttribute{Required: true, MarkdownDescription: "Subnet in that VPC."},
					"security_group": schema.StringAttribute{Optional: true, MarkdownDescription: "Name of a security group for the nodes. The platform does not check that it exists."},
				},
			},
			"boot_disk_size_gb": schema.Int64Attribute{
				Optional: true,
				MarkdownDescription: "Boot disk of each node in GB, for pools of virtual machines only (bare-metal pools refuse it). It must lie inside the range of the compute SKU. " +
					"Changing it replaces the whole cluster.",
			},
			"assign_public_ip": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Give the nodes a public IP. The platform assigns public IPs to all worker nodes or to none, so every worker pool must carry the same value.",
			},
		}
		// Labels, annotations and taints of the nodes of the group (the control plane and every pool).
		attrs["labels"] = schema.MapAttribute{Optional: true, ElementType: types.StringType, MarkdownDescription: "Kubernetes labels of the group's nodes. The map replaces the group's labels."}
		attrs["annotations"] = schema.MapAttribute{Optional: true, ElementType: types.StringType, MarkdownDescription: "Kubernetes annotations of the group's nodes. The map replaces the group's annotations."}
		attrs["taints"] = schema.ListNestedAttribute{
			Optional:            true,
			MarkdownDescription: "Kubernetes taints of the group's nodes. The list replaces the group's taints.",
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"key":    schema.StringAttribute{Required: true},
				"value":  schema.StringAttribute{Optional: true},
				"effect": schema.StringAttribute{Required: true, MarkdownDescription: "`NoSchedule`, `PreferNoSchedule` or `NoExecute`."},
			}},
		}
		if isControlPlane {
			attrs["dedicated"] = schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Dedicate the control plane: workloads do not run on it, so the cluster needs at least one worker pool (the plan fails with none). It cannot change once the cluster exists.",
			}
			overrideAttrs := func(component string) schema.Attribute {
				return schema.SingleNestedAttribute{
					Optional:            true,
					MarkdownDescription: "Extra arguments and volumes of the " + component + ".",
					Attributes: map[string]schema.Attribute{
						"extra_args":          schema.MapAttribute{Optional: true, ElementType: types.StringType, MarkdownDescription: "Extra command-line arguments, flag name (without dashes) to value."},
						"extra_volumes":       schema.StringAttribute{Optional: true, MarkdownDescription: "Extra volumes, as YAML text, in the form the platform stores them."},
						"extra_volume_mounts": schema.StringAttribute{Optional: true, MarkdownDescription: "Extra volume mounts, as YAML text, in the form the platform stores them."},
					},
				}
			}
			attrs["component_overrides"] = schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Customize the control-plane components. Arguments set outside Terraform (in the console) are kept.",
				Attributes: map[string]schema.Attribute{
					"kube_apiserver":          overrideAttrs("kube-apiserver"),
					"kube_controller_manager": overrideAttrs("kube-controller-manager"),
					"kube_scheduler":          overrideAttrs("kube-scheduler"),
				},
			}
			// The platform installs one key per cluster, for every node, so only the control plane carries it; a
			// worker pool has no such attribute. There is no password attribute: an SSH key is the way to log in.
			attrs["ssh_key"] = schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Name of an existing SSH key resource of the workspace to install on every node of the cluster (the control plane and all worker pools); an inline public key is not accepted. " +
					"This is the way to log in to the nodes: there is no password attribute. The platform installs it when the cluster is created and cannot change it afterwards, " +
					"so naming another key replaces the cluster. Changing the public key of the `gpupaas_ssh_key` resource does not.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			}
			attrs["node_count"] = schema.Int64Attribute{Required: true, MarkdownDescription: "Number of control-plane nodes: `1`, or `3` for high availability. You can raise it later (for example from 1 to 3); the platform cannot remove control-plane nodes, so lowering it fails the plan."}
			attrs["name"] = schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("control-plane"), MarkdownDescription: "Name of the control-plane group. Changing it replaces the cluster."}
			attrs["scaling_mode"] = schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("manual"), MarkdownDescription: "Scaling mode; the control plane is always `manual`."}
			attrs["compute_type"] = schema.StringAttribute{Computed: true, PlanModifiers: useState, MarkdownDescription: "`CPU`, `GPU` or `CUSTOM` (a bare-metal SKU without a catalog GPU), derived by the platform from the SKU."}
		} else {
			attrs["node_count"] = schema.Int64Attribute{
				Optional: true,
				MarkdownDescription: "Number of nodes. Required with `scaling_mode = \"manual\"`. With `scaling_mode = \"automatic\"` leave it out: the platform starts a new pool at `min_nodes`, " +
					"the autoscaler then moves the size between `min_nodes` and `max_nodes`, and Terraform does not set it back. A value given for an automatic pool is only a starting size " +
					"between the bounds, and is ignored for a pool that already runs.",
			}
			attrs["name"] = schema.StringAttribute{Required: true, MarkdownDescription: "Name of the worker pool. It identifies the pool: renaming one removes it and adds a new one."}
			attrs["scaling_mode"] = schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("manual"), MarkdownDescription: "`manual` (a fixed `node_count`, the default) or `automatic` (between `min_nodes` and `max_nodes`)."}
			attrs["min_nodes"] = schema.Int64Attribute{Optional: true, MarkdownDescription: "Smallest size of an automatic pool. Only with `scaling_mode = \"automatic\"`."}
			attrs["kubernetes_version"] = schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Kubernetes version of the pool's nodes, for example `1.35` (the platform resolves the latest patch) or `v1.35.4`. " +
					"A pool is upgraded on its own: set this to the next minor version. A pool is never above the control plane (`spec.kubernetes_version`), never more than three minor versions below it, " +
					"moves one minor version at a time and never down. Left out, the pool stays at the version it runs (shown here), so raising `spec.kubernetes_version` upgrades the control plane only; " +
					"to upgrade the whole cluster, set the pool versions in the same apply. A new pool is created at the control plane's version. " +
					"Needs a controller that keeps a version per pool.",
			}
			attrs["max_nodes"] = schema.Int64Attribute{Optional: true, MarkdownDescription: "Largest size of an automatic pool. Only with `scaling_mode = \"automatic\"`."}
		}
		return attrs
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: "A first-class managed Kubernetes cluster (MKS), created from a cluster profile (Kubernetes SKU). " +
			"Creating the resource provisions the cluster and waits until it is running, which takes many minutes. " +
			"The cluster is declarative: change `kubernetes_version` to upgrade it, and `worker_pools` (or their `node_count`) to resize it. " +
			"On a controller that keeps a Kubernetes version per pool, the control plane and each worker pool upgrade independently: `kubernetes_version` is the control plane's, and a pool moves only when its own `kubernetes_version` is set. " +
			"Use the `gpupaas_kubernetes_sku` data source to see which versions, SKUs, images and datacenters a profile allows; " +
			"Terraform checks your values against the profile at plan time. " +
			"A change that fails (a worker pool whose nodes do not join, for example) leaves the cluster holding the requested spec. When the platform offers the deployed configuration, Terraform reads what is really deployed, so the next plan shows the change again and an apply retries it. " +
			"A create that ends with failed nodes leaves the cluster in the state as tainted, and a plain `terraform apply` then destroys it and creates it again, which on a large cluster rebuilds the healthy nodes too. " +
			"To retry in place, run `terraform untaint <address>`, set or change `redeploy_trigger`, and apply: the platform provisions the cluster again from its stored spec and decides itself whether to redo only the failed nodes.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`<project>/<workspace>/<name>`, or `<project>/<name>` for a project-scoped cluster.",
				PlanModifiers:       useState,
			},
			"metadata": md,
			"spec": schema.SingleNestedAttribute{
				Required: true,
				Attributes: map[string]schema.Attribute{
					"profile_name": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "The cluster profile (Kubernetes SKU) to create the cluster from. Changing it replaces the cluster.",
						PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
					},
					"kubernetes_version": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "Kubernetes version, for example `1.36` (the platform resolves the latest patch) or `v1.36.4`. Changing it upgrades the cluster, or the control plane only on a controller that keeps a version per pool: the worker pools then stay where they are until their own `kubernetes_version` is set.",
					},
					"location": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "Datacenter the cluster and all its nodes are placed in, one of the profile's datacenters. Changing it replaces the cluster.",
						PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
					},
					"blueprint": schema.SingleNestedAttribute{
						Optional:      true,
						Computed:      true,
						PlanModifiers: []planmodifier.Object{objectplanmodifier.UseStateForUnknown()},
						Attributes: map[string]schema.Attribute{
							"name":    schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: useState},
							"version": schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: useState},
						},
						MarkdownDescription: "Blueprint applied to the cluster. Defaults to the profile's blueprint.",
					},
					"networking": schema.SingleNestedAttribute{
						Optional:      true,
						Computed:      true,
						PlanModifiers: []planmodifier.Object{objectplanmodifier.UseStateForUnknown()},
						Attributes: map[string]schema.Attribute{
							"pod_subnet":     schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: useState, MarkdownDescription: "Pod CIDR, for example `10.244.0.0/16`. Changing it replaces the cluster."},
							"service_subnet": schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: useState, MarkdownDescription: "Service CIDR, for example `10.96.0.0/12`. Changing it replaces the cluster."},
							"cni_name":       schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: useState, MarkdownDescription: "CNI plug-in, for example `Calico`. Changing it replaces the cluster."},
							"cni_version":    schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: useState, MarkdownDescription: "Version of the CNI plug-in. Changing it replaces the cluster."},
						},
						MarkdownDescription: "Pod and service CIDRs and the CNI. Defaults come from the profile. The VPC and subnet are not set here: each pool, and the control plane, takes its own `network`.",
					},
					"control_plane": schema.SingleNestedAttribute{
						Required:            true,
						Attributes:          groupAttrs(true),
						MarkdownDescription: "The control-plane nodes: 1 node, or 3 for high availability. You can raise the size later (for example from 1 to 3 for high availability) but not lower it.",
					},
					"worker_pools": schema.ListNestedAttribute{
						Optional:            true,
						MarkdownDescription: "Worker node pools. Add, remove or resize pools by editing this list; pools are identified by `name`.",
						NestedObject:        schema.NestedAttributeObject{Attributes: groupAttrs(false)},
					},
					"tags": schema.MapAttribute{Optional: true, ElementType: types.StringType, MarkdownDescription: "Tags for the cluster."},
					"extra_cloud_init": schema.StringAttribute{
						Optional:   true,
						Sensitive:  true,
						Validators: []validator.String{base64Validator{what: "spec.extra_cloud_init"}, noShebangValidator{what: "spec.extra_cloud_init"}},
						MarkdownDescription: "Shell commands run when each node of the cluster is bootstrapped, **base64-encoded**: the API takes it encoded and the provider sends it as written. " +
							"Encode it in the configuration, for example `base64encode(file(\"init.sh\"))`; a value that is not valid base64 fails the plan. " +
							"Write only the commands, **without a shebang line** (`#!/bin/bash`): the platform adds the shebang itself and places your commands and its own command after it, so a shebang of your own makes the user data fail and the plan refuses it. " +
							"It is a script, not a cloud-config document. " +
							"This differs from the `user_data` of a VM or bare-metal instance, which is plain text. " +
							"It is one value for the whole cluster: the platform has no per-node or per-pool user data. Leave it out to keep the SKU default.",
					},
					"kubelet": schema.SingleNestedAttribute{
						Optional:            true,
						MarkdownDescription: "Kubelet settings of every node of the cluster.",
						Attributes: map[string]schema.Attribute{
							"extra_args": schema.MapAttribute{Optional: true, ElementType: types.StringType, MarkdownDescription: "Extra kubelet arguments, flag name (without dashes) to value, for example `maxpods = \"100\"`. Arguments set outside Terraform are kept."},
						},
					},
					"contract_term": schema.StringAttribute{
						Optional:            true,
						Computed:            true,
						PlanModifiers:       useState,
						MarkdownDescription: "Billing contract term in months (`0` is on demand). Must be one the profile allows.",
					},
				},
			},
			"redeploy_trigger": redeployTriggerAttribute("cluster"),
			"timeouts": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Time limits as durations such as `45m`. Defaults: create 60m, update 60m, delete 30m.",
				Attributes: map[string]schema.Attribute{
					"create": schema.StringAttribute{Optional: true},
					"update": schema.StringAttribute{Optional: true},
					"delete": schema.StringAttribute{Optional: true},
				},
			},
			"status": schema.SingleNestedAttribute{
				Computed: true,
				Attributes: map[string]schema.Attribute{
					"phase":              schema.StringAttribute{Computed: true, MarkdownDescription: "Normalized status: `provisioning`, `running`, `updating`, `upgrading`, `degraded`, `error`, `destroying`, ..."},
					"status":             schema.StringAttribute{Computed: true, MarkdownDescription: "Raw status as reported by the API, for example `MKS_CLUSTER_STATUS_RUNNING`."},
					"reason":             schema.StringAttribute{Computed: true},
					"action":             schema.StringAttribute{Computed: true},
					"cluster_id":         schema.StringAttribute{Computed: true, MarkdownDescription: "Identifier of the cluster in the Kubernetes management plane."},
					"kubernetes_version": schema.StringAttribute{Computed: true, MarkdownDescription: "Exact Kubernetes version the cluster runs, for example `v1.36.4`."},
					"node_count":         schema.Int64Attribute{Computed: true, MarkdownDescription: "Number of nodes registered with the cluster."},
					"available_kubernetes_versions": schema.ListAttribute{
						Computed: true, ElementType: types.StringType,
						MarkdownDescription: "Versions the cluster can be upgraded to: one minor version at a time, never a downgrade.",
					},
					"nodes": schema.ListNestedAttribute{
						Computed: true,
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"hostname":           schema.StringAttribute{Computed: true},
							"node_pool":          schema.StringAttribute{Computed: true, MarkdownDescription: "`master` for control-plane nodes, otherwise the worker pool name."},
							"kubernetes_version": schema.StringAttribute{Computed: true},
							"private_ip":         schema.StringAttribute{Computed: true, MarkdownDescription: "Private IP of the node. Null on controllers older than release v3.1.41."},
							"roles":              schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "`Master` and/or `Worker`."},
							"operating_system":   schema.StringAttribute{Computed: true},
							"arch":               schema.StringAttribute{Computed: true},
							"status":             schema.StringAttribute{Computed: true, MarkdownDescription: "The platform's own status word for the node, for example `READY`."},
						}},
					},
				},
			},
		},
	}
}

func (r *mksClusterResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.pd = providerData(req.ProviderData, &resp.Diagnostics)
}

func (r *mksClusterResource) clusters(project, workspace string) typed.MKSClusterInterface {
	if workspace == "" {
		return r.pd.Clientset.V1alpha1().MKSClusters(project)
	}
	return r.pd.Clientset.V1alpha1().Workspaces(project).MKSClusters(workspace)
}

// nodesOf reads the registered nodes of a cluster; it returns nil when they cannot be read,
// because a missing node list must not fail a refresh.
func (r *mksClusterResource) nodesOf(ctx context.Context, project, cluster string) *apiv1.MKSNodeList {
	list, err := r.pd.Clientset.V1alpha1().MKSNodes(project).ListForCluster(ctx, cluster)
	if err != nil {
		return nil
	}
	return list
}

func (t *mksTimeoutsModel) get(kind string, def time.Duration, diags *diag.Diagnostics) time.Duration {
	if t == nil {
		return def
	}
	var v types.String
	switch kind {
	case "create":
		v = t.Create
	case "update":
		v = t.Update
	case "delete":
		v = t.Delete
	}
	if v.IsNull() || v.IsUnknown() || v.ValueString() == "" {
		return def
	}
	d, err := time.ParseDuration(v.ValueString())
	if err != nil || d <= 0 {
		diags.AddAttributeError(path.Root("timeouts").AtName(kind), "Invalid timeout", fmt.Sprintf("%q is not a positive duration such as 30m: %v", v.ValueString(), err))
		return def
	}
	return d
}

// addMKSFailure turns a failed run into a Terraform error with the status and the platform's reason. The workflow
// errors and logs behind the cluster are internal and are not shown (RC-58063).
func (r *mksClusterResource) addMKSFailure(ctx context.Context, diags *diag.Diagnostics, summary, project, workspace, cluster string, err error) {
	r.addMKSFailureHint(ctx, diags, summary, project, workspace, cluster, err, "")
}

// clusterTaintedHint is added to a failed create, which leaves the cluster in the state as tainted: the next apply
// would destroy and create it again, and an untaint with a new redeploy_trigger is the way to retry in place.
const clusterTaintedHint = "The cluster exists and is tracked in the state as tainted, so a plain apply would destroy it and create it again. " +
	"To retry without destroying it, untaint it (`terraform untaint <address>` or `tofu untaint <address>`), set or change `redeploy_trigger`, and apply: " +
	"the platform starts provisioning the cluster again from its stored spec. To start over, run destroy."

// clusterRedeployHint is added to a failed redeploy: the state keeps the previous redeploy_trigger, so the next
// plan shows the redeploy again.
const clusterRedeployHint = "The state keeps the previous `redeploy_trigger`, so the next plan shows the redeploy again: apply to retry it, or change `redeploy_trigger` to a new value. To start over, run destroy."

// addMKSFailureHint is addMKSFailure with a paragraph of advice after the platform's reason.
func (r *mksClusterResource) addMKSFailureHint(ctx context.Context, diags *diag.Diagnostics, summary, project, workspace, cluster string, err error, hint string) {
	detail := err.Error()
	var failed *typed.MKSClusterFailedError
	if errors.As(err, &failed) {
		detail = fmt.Sprintf("Status %q after %q: %s", failed.Phase, failed.Action, failed.Reason)
	}
	if hint != "" {
		detail += "\n\n" + hint
	}
	diags.AddError(summary, detail)
}

// updateDone completes an update when the cluster is RUNNING with the requested spec and the
// workflow behind the update has finished. The live platform keeps a cluster RUNNING while an update
// runs and after it fails (only the reason changes), so status and spec alone cannot tell success
// from failure; the compute instance of the cluster itself can. priorFailed says that instance was
// already failed before the update: it then counts as a new failure only after the update's workflow
// has been seen running, because until then the failed state is the previous run's.
func updateDone(ctx context.Context, ci typed.ComputeInstanceInterface, name string, want apiv1.MKSClusterSpec, priorFailed bool, priorTrigger string) func(*apiv1.MKSCluster) (bool, error) {
	matches := typed.MKSClusterMatches(want)
	sawActive := !priorFailed
	unreadable := 0
	return func(obj *apiv1.MKSCluster) (bool, error) {
		ok, err := matches(obj)
		if err != nil || !ok {
			return ok, err
		}
		inst, gerr := ci.Get(ctx, name, gpupaas.GetOptions{})
		switch {
		case gpupaas.IsNotFound(gerr):
			return true, nil // no backing instance: the cluster status is all there is
		case gerr != nil:
			// A failed read says nothing about the update workflow: keep waiting, and give up after a
			// run of failures instead of calling the update done.
			if unreadable++; unreadable >= maxHiddenReadErrors {
				return false, fmt.Errorf("cannot read the compute instance of cluster %q to confirm the update: %w", name, gerr)
			}
			return false, nil
		case inst.Status.InProgress():
			unreadable = 0
			sawActive = true
			return false, nil
		case inst.Status.Failed():
			unreadable = 0
			// A new run has a new trigger id: a failure of it is this update's even when the run
			// was never seen in progress (it ran between two polls).
			if t := inst.Status.TriggerID(); t != "" && t != priorTrigger {
				sawActive = true
			}
			if !sawActive {
				return false, nil
			}
			return false, &typed.MKSClusterFailedError{Name: name, Phase: obj.Status.Phase(), Action: "update", Reason: obj.Status.Reason, Cluster: obj}
		}
		return true, nil
	}
}

// hiddenInstanceRun reports whether the compute instance behind a first-class object is failed and
// the id of its latest run. An unreadable instance gives (false, "").
func hiddenInstanceRun(ctx context.Context, ci typed.ComputeInstanceInterface, name string) (failed bool, trigger string) {
	inst, err := ci.Get(ctx, name, gpupaas.GetOptions{})
	if err != nil {
		return false, ""
	}
	return inst.Status.Failed(), inst.Status.TriggerID()
}

func truncate(s string, n int) string {
	// cut by characters, not bytes: a multi-byte character split in two is invalid UTF-8, which the protocol refuses
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

// errNodeListUnreadable reports that the node list could not be read, so the node check was skipped.
var errNodeListUnreadable = errors.New("the node list could not be read")

// waitForNodes polls until the cluster has registered at least want nodes. The cluster status
// can return to RUNNING before a new node has joined, so node count is the completion signal
// for resizes. It returns the last node list read.
func (r *mksClusterResource) waitForNodes(ctx context.Context, project, cluster string, want int) (*apiv1.MKSNodeList, error) {
	return waitForNodeList(ctx, func() *apiv1.MKSNodeList { return r.nodesOf(ctx, project, cluster) }, cluster, want)
}

// waitForNodeList is waitForNodes with the node reader passed in. After a run of unreadable lists
// it returns the last list read with errNodeListUnreadable: the cluster status has already settled,
// so the apply is not held until the timeout for a check that cannot succeed, but the caller must
// say that the check was skipped.
func waitForNodeList(ctx context.Context, read func() *apiv1.MKSNodeList, cluster string, want int) (*apiv1.MKSNodeList, error) {
	var last *apiv1.MKSNodeList
	unreadable := 0
	for {
		if list := read(); list != nil {
			unreadable = 0
			last = list
			if len(list.Items) >= want {
				return last, nil
			}
		} else if unreadable++; unreadable >= 5 {
			return last, fmt.Errorf("%w after %d attempts: cannot confirm that %d nodes of cluster %q joined", errNodeListUnreadable, unreadable, want, cluster)
		}
		select {
		case <-ctx.Done():
			n := 0
			if last != nil {
				n = len(last.Items)
			}
			return last, fmt.Errorf("waiting for %d nodes of cluster %q: %w (%d registered)", want, cluster, ctx.Err(), n)
		case <-time.After(pollInterval):
		}
	}
}

func (r *mksClusterResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	defer func() { resp.Diagnostics.Append(recordMetadataUserSet(ctx, req.Config, resp.Private)...) }()
	defer func() { resp.Diagnostics.Append(keepPlannedNullMetadata(ctx, req.Plan, &resp.State)...) }()
	if r.pd == nil {
		resp.Diagnostics.AddError("Provider not configured", "Provider data is nil; check provider configuration.")
		return
	}
	var plan mksResourceModel
	resp.Diagnostics.Append(decodePlan(ctx, req.Plan, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout := plan.Timeouts.get("create", defaultMKSCreateTimeout, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	project, workspace, name := plan.Metadata.Project.ValueString(), plan.Metadata.Workspace.ValueString(), plan.Metadata.Name.ValueString()
	clusters := r.clusters(project, workspace)
	obj := buildMKSCluster(plan, nil)
	// The API needs every field; take the unset ones from the profile, as the Developer Hub does.
	fillProfileDefaults(&obj.Spec, r.readClusterProfile(ctx, project, plan.Spec.ProfileName.ValueString()), r.sshKeyExists(ctx, project, workspace), nil)
	stored, err := clusters.Create(ctx, obj, gpupaas.CreateOptions{})
	if err != nil {
		if kept := r.keptAfterFailedCreate(ctx, clusters, name, err); kept != nil {
			// The platform stores the cluster (in ERROR) even when starting its provisioning
			// fails. Keep it in state so that a destroy removes it instead of leaving it behind.
			resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(plan, kept, nil, false))...)
			resp.Diagnostics.AddError("Create mks cluster failed", fmt.Sprintf("%s\n\nThe platform kept the cluster in status %q (%s). %s",
				err.Error(), kept.Status.Phase(), kept.Status.Reason, clusterTaintedHint))
			return
		}
		handleAPIError(&resp.Diagnostics, err, "Create mks cluster", nil)
		return
	}
	// The cluster exists from here on: save state now so that a failure below leaves a tainted
	// resource that a later apply or destroy cleans up, instead of an orphan.
	resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(plan, stored, nil, false))...)

	done, err := typed.WaitForMKSCluster(ctx, clusters, name, typed.MKSWaitOptions{Interval: pollInterval, Done: typed.MKSClusterRunning, Stable: 2})
	if done != nil {
		resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(plan, done, nil, false))...)
	}
	if err != nil {
		r.addMKSFailureHint(ctx, &resp.Diagnostics, "Cluster provisioning failed", project, workspace, name, err, clusterTaintedHint)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(plan, done, r.nodesOf(ctx, project, name), false))...)
}

func (r *mksClusterResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.pd == nil {
		return
	}
	var state mksResourceModel
	resp.Diagnostics.Append(decodeState(ctx, req.State, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, workspace, name := state.Metadata.Project.ValueString(), state.Metadata.Workspace.ValueString(), state.Metadata.Name.ValueString()
	srv, err := r.clusters(project, workspace).Get(ctx, name, gpupaas.GetOptions{})
	if err != nil {
		handleAPIError(&resp.Diagnostics, err, "Read mks cluster", func() { resp.State.RemoveResource(ctx) })
		return
	}
	srv = r.asDeployed(ctx, project, workspace, name, srv)
	model := mksClusterModelFromServer(state, srv, r.nodesOf(ctx, project, name), true)
	resp.Diagnostics.Append(resp.State.Set(ctx, model)...)
}

// mksDeployedSettle bounds how long a successful update waits for the platform to report the new spec as deployed.
const mksDeployedSettle = 2 * time.Minute

// waitDeployedInSync polls the deployed config until it is in sync. It gives up quietly: on a platform without the
// route, when nothing is deployed yet, and when the time is up, because the update itself already succeeded.
func waitDeployedInSync(ctx context.Context, clusters typed.MKSClusterInterface, name string) {
	ctx, cancel := context.WithTimeout(ctx, mksDeployedSettle)
	defer cancel()
	for {
		dc, err := clusters.DeployedConfig(ctx, name)
		if err != nil || dc.InSync || dc.Config == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pollInterval):
		}
	}
}

// asDeployed returns the cluster with the spec the platform last finished deploying, when that differs from the
// requested one. The cluster resource holds the requested spec: a day-2 change that fails or is cancelled has already
// replaced it, so a plain read shows the change as if it had been applied and the plan against an unchanged
// configuration is empty. The deployed config shows what is really there, so the plan shows the change again and an
// apply retries it. A platform without the route, or a failed call, leaves the plain read as it is.
func (r *mksClusterResource) asDeployed(ctx context.Context, project, workspace, name string, srv *apiv1.MKSCluster) *apiv1.MKSCluster {
	dc, err := r.clusters(project, workspace).DeployedConfig(ctx, name)
	if err != nil || dc.InSync || dc.Config == nil {
		return srv
	}
	out := *srv
	out.Spec = dc.Config.Spec
	return &out
}

func (r *mksClusterResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	defer func() { resp.Diagnostics.Append(recordMetadataUserSet(ctx, req.Config, resp.Private)...) }()
	defer func() { resp.Diagnostics.Append(keepPlannedNullMetadata(ctx, req.Plan, &resp.State)...) }()
	defer func() {
		resp.Diagnostics.Append(keepPlannedStatus(ctx, req.Plan, &resp.State, append(append([]string{}, clusterStableStatus...), clusterUnchangedStatus...)...)...)
	}()
	defer func() {
		resp.Diagnostics.Append(keepPlannedStatusWhenSettled(ctx, req.Plan, &resp.State, resp.Diagnostics.HasError(), settledStatus...)...)
	}()
	if r.pd == nil {
		return
	}
	var plan, state mksResourceModel
	resp.Diagnostics.Append(decodePlan(ctx, req.Plan, &plan)...)
	resp.Diagnostics.Append(decodeState(ctx, req.State, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout := plan.Timeouts.get("update", defaultMKSUpdateTimeout, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	project, workspace, name := plan.Metadata.Project.ValueString(), plan.Metadata.Workspace.ValueString(), plan.Metadata.Name.ValueString()
	clusters := r.clusters(project, workspace)
	// A finished update is deployed a moment later than the cluster reads RUNNING: wait for that, so the refresh that
	// follows does not read the old deployed spec and plan the change again.
	defer func() {
		if !resp.Diagnostics.HasError() {
			waitDeployedInSync(ctx, clusters, name)
		}
	}()
	// Start from what the API holds now: apply replaces the whole spec, so everything the
	// provider does not manage must be sent back, and the revision lets the API reject a
	// concurrent change instead of overwriting it.
	current, err := clusters.Get(ctx, name, gpupaas.GetOptions{})
	if err != nil {
		handleAPIError(&resp.Diagnostics, err, "Read mks cluster", nil)
		return
	}
	// What changed is judged against what is deployed, not against the requested spec a failed update left behind:
	// otherwise the retry looks like no change and nothing is sent. The requested spec stays the base of the request.
	deployed := r.asDeployed(ctx, project, workspace, name, current)
	priorFailed, priorTrigger := hiddenInstanceRun(ctx, hiddenInstances(r.pd, project, workspace), name)
	obj := buildMKSClusterAfter(plan, current, &state)
	// A pool added in this update needs the same defaults a new cluster gets; groups the cluster
	// already has keep what it holds.
	fillProfileDefaults(&obj.Spec, r.readClusterProfile(ctx, project, plan.Spec.ProfileName.ValueString()), r.sshKeyExists(ctx, project, workspace), &current.Spec)
	// A Kubernetes version or blueprint change has an API of its own, the one the console uses (POST .../upgrade): sent
	// through the apply it is not an upgrade. The upgrades run first, one at a time, each against the cluster as the
	// one before left it: the control plane (with the blueprint) and then the worker pools that move. Whatever else
	// changed in this update is sent after them.
	for _, up := range clusterUpgrades(obj.Spec, deployed.Spec) {
		if _, uerr := clusters.Upgrade(ctx, name, up); uerr != nil {
			handleAPIError(&resp.Diagnostics, uerr, "Upgrade mks cluster", nil)
			return
		}
		done, werr := typed.WaitForMKSCluster(ctx, clusters, name, typed.MKSWaitOptions{Interval: pollInterval, Done: upgradeDone(up), Stable: mksStableRunning})
		if werr == nil && up.Scope == apiv1.MKSUpgradeScopeNodePools {
			// A pool-only upgrade leaves the cluster RUNNING: wait on the pools themselves.
			moved := map[string]string{}
			for _, pool := range up.NodePools {
				moved[pool] = up.K8sVersion
			}
			werr = waitForPoolVersions(ctx, clusters, name, moved)
		}
		if werr != nil {
			if done != nil {
				resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(state, done, nil, false))...)
			}
			r.addMKSFailure(ctx, &resp.Diagnostics, "Cluster upgrade failed", project, workspace, name, werr)
			return
		}
		// The upgrade is deployed a moment after the cluster reads RUNNING again: wait for that, or the next step
		// would compare with the old spec and send the same change once more.
		waitDeployedInSync(ctx, clusters, name)
		fresh, gerr := clusters.Get(ctx, name, gpupaas.GetOptions{})
		if gerr != nil {
			handleAPIError(&resp.Diagnostics, gerr, "Read mks cluster", nil)
			return
		}
		current = fresh
		deployed = r.asDeployed(ctx, project, workspace, name, current)
		obj = buildMKSClusterAfter(plan, current, &state)
		fillProfileDefaults(&obj.Spec, r.readClusterProfile(ctx, project, plan.Spec.ProfileName.ValueString()), r.sshKeyExists(ctx, project, workspace), &current.Spec)
	}
	// Tags have a route of their own that edits them in place, without a redeploy. A controller without it
	// (404, 405, 501) gets the full update below.
	// A redeploy asked for with redeploy_trigger sends the full spec even when only tags changed or nothing did; the
	// state keeps the previous trigger until the run has finished, so a failed redeploy shows again in the next plan.
	redeploy := redeployRequested(plan.RedeployTrigger, state.RedeployTrigger)
	interim := plan
	interim.RedeployTrigger = state.RedeployTrigger
	if patch, ok := tagsOnlyPatch(obj, deployed); ok && !redeploy {
		stored, err := clusters.UpdateMetadata(ctx, name, patch)
		switch {
		case err == nil:
			// The answer to the patch is not guaranteed to carry the status: read the cluster again.
			if fresh, gerr := clusters.Get(ctx, name, gpupaas.GetOptions{}); gerr == nil {
				stored = fresh
			} else if stored.Status.Status == "" {
				stored.Status = current.Status
			}
			// The live controller starts a node reconcile after a metadata change: the cluster reads UPDATING
			// ("Compute allocation in progress") for a minute or so, then RUNNING again. Wait for that, so the
			// state does not keep the transient phase and a change made right after does not meet a busy
			// cluster. A cluster that was not running before is left as it is.
			var waitErr error
			if current.Status.Running() {
				done, werr := typed.WaitForMKSCluster(ctx, clusters, name, typed.MKSWaitOptions{Interval: pollInterval, Done: typed.MKSClusterRunning, Stable: mksStableRunning})
				if done != nil {
					stored = done
				}
				waitErr = werr
			}
			resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(plan, stored, r.nodesOf(ctx, project, name), true))...)
			if waitErr != nil {
				r.addMKSFailure(ctx, &resp.Diagnostics, "Cluster update failed", project, workspace, name, waitErr)
			}
			return
		case !metadataRouteMissing(err):
			handleAPIError(&resp.Diagnostics, err, "Update mks cluster metadata", nil)
			return
		}
	}
	// A redeploy asked for with nothing else changed goes to the platform's own redeploy route (the one the UI uses):
	// it starts provisioning again from the stored spec. When the spec changed too, the full update below carries both.
	// The route is allowed only from ERROR or DEGRADED: from any other state the full update is sent instead.
	if ph := current.Status.Phase(); redeploy && sameRequest(obj, current) && (ph == apiv1.MKSPhaseError || ph == apiv1.MKSPhaseDegraded) {
		stored, err := clusters.Redeploy(ctx, name)
		var apiErr *gpupaas.APIError
		switch {
		case err == nil:
			resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(interim, stored, nil, false))...)
			done, werr := typed.WaitForMKSCluster(ctx, clusters, name, typed.MKSWaitOptions{Interval: pollInterval, Done: typed.MKSClusterRunning, Stable: 2})
			if done != nil {
				resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(interim, done, nil, false))...)
			}
			if werr != nil {
				r.addMKSFailureHint(ctx, &resp.Diagnostics, "Cluster redeploy failed", project, workspace, name, werr, clusterRedeployHint)
				return
			}
			resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(plan, done, r.nodesOf(ctx, project, name), false))...)
			return
		case !(errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusPreconditionFailed):
			handleAPIError(&resp.Diagnostics, err, "Redeploy mks cluster", nil)
			return
		}
	}
	if !redeploy && sameRequest(obj, deployed) {
		// Only Terraform-side settings changed (timeouts): nothing to send, and
		// re-applying the cluster would start a redeploy.
		resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(plan, current, r.nodesOf(ctx, project, name), true))...)
		return
	}
	stored, err := clusters.Update(ctx, obj, gpupaas.UpdateOptions{})
	if err != nil {
		handleAPIError(&resp.Diagnostics, err, "Update mks cluster", nil)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(interim, stored, nil, false))...)

	done, err := typed.WaitForMKSCluster(ctx, clusters, name, typed.MKSWaitOptions{Interval: pollInterval, Done: updateDone(ctx, hiddenInstances(r.pd, project, workspace), name, obj.Spec, priorFailed, priorTrigger), Stable: mksStableRunning})
	if done != nil {
		resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(interim, done, nil, false))...)
	}
	if err != nil {
		r.addMKSFailure(ctx, &resp.Diagnostics, "Cluster update failed", project, workspace, name, err)
		return
	}
	// A change to worker pools only leaves the cluster RUNNING: wait on the pools themselves.
	if perr := waitForPoolVersions(ctx, clusters, name, poolVersionsMoved(obj.Spec, deployed.Spec)); perr != nil {
		resp.Diagnostics.AddError("Pool upgrade did not finish", perr.Error())
		return
	}
	nodes, err := r.waitForNodes(ctx, project, name, expectedNodes(obj.Spec))
	switch {
	case errors.Is(err, errNodeListUnreadable):
		resp.Diagnostics.AddWarning("Node check skipped", err.Error()+". The cluster itself reports RUNNING and the update completed.")
	case err != nil:
		resp.Diagnostics.AddError("Cluster nodes did not join", err.Error())
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, mksClusterModelFromServer(plan, done, nodes, false))...)
}

func (r *mksClusterResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.pd == nil {
		return
	}
	var state mksResourceModel
	resp.Diagnostics.Append(decodeState(ctx, req.State, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout := state.Timeouts.get("delete", defaultMKSDeleteTimeout, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	name := state.Metadata.Name.ValueString()
	clusters := r.clusters(state.Metadata.Project.ValueString(), state.Metadata.Workspace.ValueString())
	// There is no forced delete here, neither an argument nor an automatic retry: the platform allows it for
	// operations administrators only. A refusal that offers force=true is reported with what the user can do.
	err := clusters.Delete(ctx, name, gpupaas.DeleteOptions{IgnoreNotFound: true})
	if err != nil && strings.Contains(err.Error(), "force=true") {
		resp.Diagnostics.AddError("Delete mks cluster failed", err.Error()+"\n\nIf the cluster is still provisioning, wait until it is running or has failed, then run terraform destroy again. If it failed before anything was created, only a platform administrator can remove it: a forced delete is available to administrators only.")
		return
	}
	if err != nil {
		handleAPIError(&resp.Diagnostics, err, "Delete mks cluster", nil)
		return
	}
	_, err = typed.WaitForMKSCluster(ctx, clusters, name, typed.MKSWaitOptions{Interval: pollInterval, Done: typed.MKSClusterGone, GoneIsDone: true})
	if err == nil {
		err = r.waitForBackingInstance(ctx, state.Metadata.Project.ValueString(), state.Metadata.Workspace.ValueString(), name)
	}
	if err != nil {
		r.addMKSFailure(ctx, &resp.Diagnostics, "Cluster teardown failed", state.Metadata.Project.ValueString(), state.Metadata.Workspace.ValueString(), name, err)
		var failed *typed.MKSClusterFailedError
		if errors.As(err, &failed) {
			resp.Diagnostics.AddWarning("Teardown can be retried", "Run terraform destroy again to retry the teardown; the cluster is kept in state until it is gone.")
		}
	}
}

func (r *mksClusterResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	project, workspace, name, err := ParseFlexibleScopedImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", "Use <project>/<workspace>/<name>, or <project>/<name> for a project-scoped cluster: "+err.Error())
		return
	}
	if workspace == "" {
		// Without a workspace the ID reaches only project-scoped objects. Say so when there is none, instead of
		// failing later with "Cannot import non-existent remote object".
		if _, gerr := r.clusters(project, "").Get(ctx, name, gpupaas.GetOptions{}); gpupaas.IsNotFound(gerr) {
			resp.Diagnostics.AddError("Invalid import ID", noProjectScopedHint("cluster", "gpupaas_kubernetes_cluster", project, name))
			return
		}
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("metadata").AtName("project"), project)...)
	if workspace != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("metadata").AtName("workspace"), workspace)...)
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("metadata").AtName("name"), name)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), mksClusterID(project, workspace, name))...)
}

// keptAfterFailedCreate returns the cluster the platform stored although the create call failed,
// or nil. A 409 means the name belonged to an existing cluster, which is never adopted.
func (r *mksClusterResource) keptAfterFailedCreate(ctx context.Context, clusters typed.MKSClusterInterface, name string, createErr error) *apiv1.MKSCluster {
	var apiErr *gpupaas.APIError
	if errors.As(createErr, &apiErr) && apiErr.StatusCode == 409 {
		return nil
	}
	kept, err := clusters.Get(ctx, name, gpupaas.GetOptions{})
	if err != nil {
		return nil
	}
	return kept
}

// sshKeyExists returns a lookup for SSH keys in the cluster's workspace (or project).
func (r *mksClusterResource) sshKeyExists(ctx context.Context, project, workspace string) func(string) bool {
	return func(name string) bool {
		var err error
		if workspace == "" {
			_, err = r.pd.Clientset.V1alpha1().SshKeys(project).Get(ctx, name, gpupaas.GetOptions{})
		} else {
			_, err = r.pd.Clientset.V1alpha1().Workspaces(project).SshKeys(workspace).Get(ctx, name, gpupaas.GetOptions{})
		}
		return keyMayExist(err)
	}
}

// keyMayExist turns the result of an SSH key lookup into "keep the key": only a definite not found
// means it is missing. On any other error the key is kept and the API stays the authority, instead
// of silently creating nodes without a key.
func keyMayExist(err error) bool {
	return err == nil || !gpupaas.IsNotFound(err)
}

// waitForBackingInstance waits until the compute instance behind a deleted cluster is gone. The
// cluster record disappears first; the instance keeps "destroying" for a while and the platform
// refuses to delete the workspace until it is done, so a dependent workspace would fail to delete.
func (r *mksClusterResource) waitForBackingInstance(ctx context.Context, project, workspace, cluster string) error {
	return waitForHiddenInstanceGone(ctx, r.pd, project, workspace, cluster)
}

// tagsOnlyPatch returns the metadata patch that makes the cluster's tags the wanted ones, when the tags are all that
// differ. The tags are sent whole and replace the stored ones; want already holds the tags the platform has from
// elsewhere (see buildMKSClusterAfter). Labels and annotations are not part of it: the platform adds labels of its
// own, and a change to them goes through the full update.
func tagsOnlyPatch(want, current *apiv1.MKSCluster) (apiv1.MKSMetadataPatch, bool) {
	same := want.DeepCopyObject().(*apiv1.MKSCluster)
	same.Spec.Tags = current.Spec.Tags
	if !sameRequest(same, current) || sameStringMap(want.Spec.Tags, current.Spec.Tags) {
		return apiv1.MKSMetadataPatch{}, false
	}
	tags := want.Spec.Tags
	if tags == nil {
		tags = map[string]string{} // an empty map clears the tags; nil would leave them alone
	}
	return apiv1.MKSMetadataPatch{Tags: tags, ReplaceTags: true}, true
}

// metadataRouteMissing reports an answer that means the controller has no metadata route.
func metadataRouteMissing(err error) bool {
	var apiErr *gpupaas.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return true
	}
	return false
}

// blueprintUpgrade returns the upgrade request for a blueprint that differs from the cluster's. A blueprint the
// plan leaves unresolved (no name) or a cluster without one asks for nothing.
func blueprintUpgrade(want, have *apiv1.MKSBlueprint) (apiv1.MKSUpgradeRequest, bool) {
	if want == nil || have == nil || want.Name == "" || (want.Name == have.Name && (want.Version == "" || want.Version == have.Version)) {
		return apiv1.MKSUpgradeRequest{}, false
	}
	return apiv1.MKSUpgradeRequest{Blueprint: want.Name, BlueprintVersion: want.Version}, true
}

// clusterUpgrades lists the upgrade requests a spec change needs, in the order to send them. The first moves the
// control plane (scope control plane, so the pools stay where they are) and carries a changed blueprint; a blueprint
// change alone is sent without a version. Then one request per target version moves the worker pools that name it.
func clusterUpgrades(want, have apiv1.MKSClusterSpec) []apiv1.MKSUpgradeRequest {
	var ups []apiv1.MKSUpgradeRequest
	up, bpChanged := blueprintUpgrade(want.Blueprint, have.Blueprint)
	cpMoved := want.KubernetesVersion != "" && have.KubernetesVersion != "" && !sameK8sVersion(want.KubernetesVersion, have.KubernetesVersion)
	if cpMoved {
		up.K8sVersion = want.KubernetesVersion
		up.Scope = apiv1.MKSUpgradeScopeControlPlane
	}
	if cpMoved || bpChanged {
		ups = append(ups, up)
	}
	byVersion := map[string][]string{}
	for pool, version := range poolVersionsMoved(want, have) {
		byVersion[version] = append(byVersion[version], pool)
	}
	versions := make([]string, 0, len(byVersion))
	for v := range byVersion {
		versions = append(versions, v)
	}
	sort.Strings(versions)
	for _, v := range versions {
		pools := byVersion[v]
		sort.Strings(pools)
		ups = append(ups, apiv1.MKSUpgradeRequest{K8sVersion: v, Scope: apiv1.MKSUpgradeScopeNodePools, NodePools: pools})
	}
	return ups
}

// upgradeDone is satisfied when the cluster runs again with what the request asked for. A blueprint version of
// "latest" is resolved by the platform, so it is matched by name only. A pool-only request changes nothing the
// cluster spec shows: the pools are waited on separately.
func upgradeDone(want apiv1.MKSUpgradeRequest) func(*apiv1.MKSCluster) (bool, error) {
	return func(obj *apiv1.MKSCluster) (bool, error) {
		if obj.Status.Failed() {
			return typed.MKSClusterRunning(obj)
		}
		if want.Scope != apiv1.MKSUpgradeScopeNodePools && want.K8sVersion != "" && !sameK8sVersion(want.K8sVersion, obj.Spec.KubernetesVersion) {
			return false, nil
		}
		if want.Blueprint != "" {
			bp := obj.Spec.Blueprint
			if bp == nil || bp.Name != want.Blueprint || (want.BlueprintVersion != "" && want.BlueprintVersion != "latest" && bp.Version != want.BlueprintVersion) {
				return false, nil
			}
		}
		return typed.MKSClusterRunning(obj)
	}
}
