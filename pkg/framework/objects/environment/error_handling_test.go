package environment

import (
	"context"
	"strings"
	"testing"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestConfigure(t *testing.T) {
	client := &dbt_cloud.Client{}

	t.Run("no provider data yet", func(t *testing.T) {
		r := &environmentResource{}
		resp := &resource.ConfigureResponse{}
		r.Configure(context.Background(), resource.ConfigureRequest{}, resp)
		if resp.Diagnostics.HasError() || r.client != nil {
			t.Fatalf("diagnostics=%v client=%v, want neither", resp.Diagnostics, r.client)
		}
	})

	t.Run("client", func(t *testing.T) {
		r := &environmentResource{}
		resp := &resource.ConfigureResponse{}
		r.Configure(context.Background(), resource.ConfigureRequest{ProviderData: client}, resp)
		if resp.Diagnostics.HasError() || r.client != client {
			t.Fatalf("diagnostics=%v, client set=%t", resp.Diagnostics, r.client == client)
		}

		single := &environmentDataSource{}
		singleResp := &datasource.ConfigureResponse{}
		single.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: client}, singleResp)
		if singleResp.Diagnostics.HasError() || single.client != client {
			t.Fatalf("single data source: diagnostics=%v, client set=%t", singleResp.Diagnostics, single.client == client)
		}

		all := &environmentsDataSources{}
		allResp := &datasource.ConfigureResponse{}
		all.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: client}, allResp)
		if allResp.Diagnostics.HasError() || all.client != client {
			t.Fatalf("all data source: diagnostics=%v, client set=%t", allResp.Diagnostics, all.client == client)
		}
	})

	t.Run("anything else is an error, not a panic", func(t *testing.T) {
		r := &environmentResource{}
		resp := &resource.ConfigureResponse{}
		r.Configure(context.Background(), resource.ConfigureRequest{ProviderData: "not a client"}, resp)
		if !resp.Diagnostics.HasError() || r.client != nil {
			t.Fatalf("diagnostics=%v client=%v, want an error and no client", resp.Diagnostics, r.client)
		}
	})
}

// A response without an id used to panic on a nil pointer.
func TestCreate_ResponseWithoutIDIsAnError(t *testing.T) {
	created := apiEnvironment(nil)
	delete(created, "id")
	client, _ := newFakeAPI(t, func(call apiCall) (int, any) {
		return 201, okEnvelope(created)
	})
	r, schemaResp := resourceUnderTest(t, client)

	resp := &resource.CreateResponse{State: tfsdk.State{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(schemaResp.Schema.Type().TerraformType(context.Background()), nil),
	}}
	r.Create(context.Background(), resource.CreateRequest{Plan: planOf(t, schemaResp, plannedCreateModel())}, resp)

	if !resp.Diagnostics.HasError() {
		t.Fatalf("Create succeeded without an environment id")
	}
	if !resp.State.Raw.IsNull() {
		t.Errorf("Create wrote state without an environment id: %s", resp.State.Raw)
	}
}

func TestErrorsNameTheEnvironment(t *testing.T) {
	client, _ := newFakeAPI(t, func(call apiCall) (int, any) {
		return 500, map[string]any{"status": map[string]any{"code": 500}}
	})
	r, schemaResp := resourceUnderTest(t, client)
	state := stateOf(t, schemaResp, storedModel())

	readResp := &resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, readResp)

	updateResp := &resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{State: state, Plan: planOf(t, schemaResp, storedModel())}, updateResp)

	deleteResp := &resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, deleteResp)

	for name, diags := range map[string]diag.Diagnostics{
		"Read":   readResp.Diagnostics,
		"Update": updateResp.Diagnostics,
		"Delete": deleteResp.Diagnostics,
	} {
		errs := diags.Errors()
		if len(errs) != 1 || !strings.Contains(errs[0].Detail(), "Environment 456 of project 123") {
			t.Errorf("%s errors = %v, want one that names environment 456 of project 123", name, errs)
		}
	}
}

// A state that cannot be read used to be ignored, and the API was called with zero ids.
func TestRead_UnreadableStateStopsBeforeTheAPI(t *testing.T) {
	client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
		return 200, okEnvelope(apiEnvironment(nil))
	})
	r, schemaResp := resourceUnderTest(t, client)

	// A state whose shape does not match the schema.
	broken := tfsdk.State{
		Schema: schemaResp.Schema,
		Raw: tftypes.NewValue(
			tftypes.Object{AttributeTypes: map[string]tftypes.Type{"name": tftypes.Number}},
			map[string]tftypes.Value{"name": tftypes.NewValue(tftypes.Number, 1)},
		),
	}
	resp := &resource.ReadResponse{State: broken}
	r.Read(context.Background(), resource.ReadRequest{State: broken}, resp)

	if !resp.Diagnostics.HasError() {
		t.Fatalf("Read succeeded on an unreadable state")
	}
	if len(*calls) != 0 {
		t.Errorf("Read called the API with an unreadable state: %+v", *calls)
	}
}
