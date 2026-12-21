package environment

import (
	"context"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
)

var (
	_ datasource.DataSource              = &environmentsDataSources{}
	_ datasource.DataSourceWithConfigure = &environmentsDataSources{}
)

func EnvironmentsDataSource() datasource.DataSource {
	return &environmentsDataSources{}
}

type environmentsDataSources struct {
	client *dbt_cloud.Client
}

func (d *environmentsDataSources) Metadata(
	_ context.Context,
	req datasource.MetadataRequest,
	resp *datasource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_environments"
}

func (d *environmentsDataSources) Read(
	ctx context.Context,
	req datasource.ReadRequest,
	resp *datasource.ReadResponse,
) {
	var config EnvironmentsDataSourceModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// 0 asks the API for the environments of every project
	projectID := int(config.ProjectID.ValueInt64())

	environments, err := d.client.GetAllEnvironments(projectID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Issue when retrieving environments",
			err.Error(),
		)
		return
	}

	state := config
	state.Environments = make([]EnvironmentDataSourceModel, 0, len(environments))
	for _, environment := range environments {
		state.Environments = append(state.Environments, environmentToDataSourceModel(environment))
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (d *environmentsDataSources) Configure(
	_ context.Context,
	req datasource.ConfigureRequest,
	resp *datasource.ConfigureResponse,
) {
	client, diags := clientFromProviderData(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.client = client
}
