package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/rodriguezst/terraform-provider-google-colab/internal/colab"
)

type accountDataSource struct{ client *colab.Client }

type accountModel struct {
	Tier          types.String `tfsdk:"tier"`
	EligibleSpecs []string     `tfsdk:"eligible_specs"`
}

func (d *accountDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_account"
}

func (d *accountDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Look up the signed-in user's Colab subscription and eligible hardware without requesting compute.",
		Attributes: map[string]schema.Attribute{
			"tier":           schema.StringAttribute{Computed: true, Description: "Colab subscription tier reported by Google. Does not indicate remaining units."},
			"eligible_specs": schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Eligible VARIANT/ACCELERATOR/SHAPE values for colab_runtime.spec."},
		},
	}
}

func (d *accountDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData != nil {
		d.client = req.ProviderData.(*colab.Client)
	}
}

func (d *accountDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	tier, specs, err := d.client.Account(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read Colab account", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, accountModel{Tier: types.StringValue(tier), EligibleSpecs: specs})...)
}
