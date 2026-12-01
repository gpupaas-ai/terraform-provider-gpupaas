package resources

import (
	"context"

	"github.com/gpupaas-ai/gpupaas-go"
	apiv1 "github.com/gpupaas-ai/gpupaas-go/apis/v1alpha1"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/gpupaas-ai/terraform-provider-gpupaas/internal/client"
)

var _ datasource.DataSourceWithConfigure = (*vpcsDataSource)(nil)

// defaultVpcProject is the project the list is asked in when none is given. The project only completes
// the URL: the answer depends on the datacenter, not on the project.
const defaultVpcProject = "system-catalog"

// NewVpcsDataSource constructs the gpupaas_vpcs data source.
func NewVpcsDataSource() datasource.DataSource { return &vpcsDataSource{} }

type vpcsDataSource struct{ pd *client.ProviderData }

type vpcSubnetModel struct {
	Name        types.String `tfsdk:"name"`
	CIDR        types.String `tfsdk:"cidr"`
	VlanID      types.String `tfsdk:"vlan_id"`
	IPAMEnabled types.Bool   `tfsdk:"ipam_enabled"`
	DHCPStartIP types.String `tfsdk:"dhcp_start_ip"`
	DHCPEndIP   types.String `tfsdk:"dhcp_end_ip"`
}

type vpcModel struct {
	Name    types.String     `tfsdk:"name"`
	CIDR    types.String     `tfsdk:"cidr"`
	Subnets []vpcSubnetModel `tfsdk:"subnets"`
}

type vpcsModel struct {
	ID         types.String `tfsdk:"id"`
	Project    types.String `tfsdk:"project"`
	Datacenter types.String `tfsdk:"datacenter"`
	Vpcs       []vpcModel   `tfsdk:"vpcs"`
}

func (d *vpcsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vpcs"
}

func (d *vpcsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dsschema.Schema{
		MarkdownDescription: "The VPCs of a datacenter, each with its subnets. Use it to find the `vpc` and `subnet` names a virtual machine, " +
			"bare-metal instance or Kubernetes pool takes. VPCs belong to a datacenter and the same VPC name can differ between datacenters, " +
			"so set `datacenter` to the datacenter the machines will be placed in. **Without `datacenter` the platform answers for its default datacenter (`default-dc`)**, " +
			"not for every datacenter, which can show VPCs that do not exist where you deploy. A datacenter without onboarded VPCs returns an empty list. " +
			"A subnet exists only inside its VPC (the same subnet name can appear in two VPCs), so pass the `vpc` and the `subnet` that belong together. " +
			"VPCs and subnets are read-only: the platform creates them during tenant onboarding. " +
			"Call it with an organization API key: a partner-level key has no single organization and the platform answers with an error.",
		Attributes: map[string]dsschema.Attribute{
			"id": dsschema.StringAttribute{Computed: true},
			"project": dsschema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "Project the list is asked in. It only completes the request URL: the project does not change the answer. Defaults to `" + defaultVpcProject + "`.",
			},
			"datacenter": dsschema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Name of the datacenter whose VPCs to list (the datacenter name, not its ID). Unset means the platform's default datacenter, `default-dc`. An unknown name is an error.",
			},
			"vpcs": dsschema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The VPCs, sorted by name.",
				NestedObject: dsschema.NestedAttributeObject{Attributes: map[string]dsschema.Attribute{
					"name": dsschema.StringAttribute{Computed: true, MarkdownDescription: "VPC name: the value of `vpc`."},
					"cidr": dsschema.StringAttribute{Computed: true, MarkdownDescription: "Address range of the VPC."},
					"subnets": dsschema.ListNestedAttribute{
						Computed:            true,
						MarkdownDescription: "The subnets inside this VPC.",
						NestedObject: dsschema.NestedAttributeObject{Attributes: map[string]dsschema.Attribute{
							"name":          dsschema.StringAttribute{Computed: true, MarkdownDescription: "Subnet name: the value of `subnet`, together with this VPC."},
							"cidr":          dsschema.StringAttribute{Computed: true, MarkdownDescription: "Address range of the subnet."},
							"vlan_id":       dsschema.StringAttribute{Computed: true, MarkdownDescription: "VLAN of the subnet."},
							"ipam_enabled":  dsschema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the platform assigns addresses (IPAM) in this subnet."},
							"dhcp_start_ip": dsschema.StringAttribute{Computed: true, MarkdownDescription: "First address of the DHCP range."},
							"dhcp_end_ip":   dsschema.StringAttribute{Computed: true, MarkdownDescription: "Last address of the DHCP range."},
						}},
					},
				}},
			},
		},
	}
}

func (d *vpcsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.pd = providerData(req.ProviderData, &resp.Diagnostics)
}

func (d *vpcsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.pd == nil {
		return
	}
	var project, datacenter types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("project"), &project)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("datacenter"), &datacenter)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p := stringOr(project, defaultVpcProject)
	api := d.pd.Clientset.V1alpha1().Vpcs(p)
	items, err := listAll(func(opts gpupaas.ListOptions) ([]apiv1.Vpc, string, error) {
		opts.Datacenter = datacenter.ValueString()
		l, err := api.List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Metadata.Continue, nil
	})
	if err != nil {
		handleAPIError(&resp.Diagnostics, err, "Read VPCs", nil)
		return
	}
	id := p + "/vpcs"
	if !datacenter.IsNull() && datacenter.ValueString() != "" {
		id += "/" + datacenter.ValueString()
	}
	m := vpcsModel{ID: types.StringValue(id), Project: types.StringValue(p), Datacenter: datacenter, Vpcs: []vpcModel{}}
	for _, v := range items {
		vm := vpcModel{Name: types.StringValue(v.Metadata.Name), CIDR: nullableString(v.Spec.CIDR), Subnets: []vpcSubnetModel{}}
		for _, s := range v.Spec.Subnets {
			vm.Subnets = append(vm.Subnets, vpcSubnetModel{
				Name: types.StringValue(s.Name), CIDR: nullableString(s.CIDR), VlanID: nullableString(s.VlanID),
				IPAMEnabled: types.BoolValue(s.IPAMEnabled), DHCPStartIP: nullableString(s.DHCPStartIP), DHCPEndIP: nullableString(s.DHCPEndIP),
			})
		}
		m.Vpcs = append(m.Vpcs, vm)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
