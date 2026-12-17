package provider

import (
	"context"
	"os"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/rodriguezst/terraform-provider-google-colab/internal/colab"
)

type colabProvider struct{ version string }

func New(version string) func() provider.Provider {
	return func() provider.Provider { return &colabProvider{version: version} }
}

func (p *colabProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "colab"
	resp.Version = p.version
}

func (p *colabProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage ephemeral Colab runtimes for the authenticated Google user.",
		Attributes: map[string]schema.Attribute{
			"access_token": schema.StringAttribute{Optional: true, Sensitive: true, Description: "Google user OAuth token with the colaboratory scope. Defaults to COLAB_ACCESS_TOKEN, then Application Default Credentials."},
		},
	}
}

func (p *colabProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config struct {
		Token types.String `tfsdk:"access_token"`
	}
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	token := os.Getenv("COLAB_ACCESS_TOKEN")
	if !config.Token.IsNull() {
		if config.Token.IsUnknown() || config.Token.ValueString() == "" {
			resp.Diagnostics.AddError("Missing Colab token", "An explicitly configured access_token must be known and nonempty. Omit it to use environment credentials.")
			return
		}
		token = config.Token.ValueString()
	}
	client, err := colab.New(ctx, token)
	if err != nil {
		resp.Diagnostics.AddError("Cannot configure Colab", "Provide Google user credentials with the colaboratory scope. "+err.Error())
		return
	}
	resp.ResourceData = client
	resp.DataSourceData = client
}

func (p *colabProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{func() resource.Resource { return &runtimeResource{} }}
}

func (p *colabProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{func() datasource.DataSource { return &accountDataSource{} }}
}

const requestTimeout = time.Minute
