package databricks_credential

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestRead_404RemovesResourceFromState checks that a credential deleted
// outside of Terraform is dropped from the state on refresh, so the next plan
// recreates it instead of failing.
func TestRead_404RemovesResourceFromState(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("unexpected request method %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"status": {"code": 404, "is_success": false, "user_message": "not found"}}`))
	}))
	defer server.Close()

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("failed to parse test server URL: %v", err)
	}
	client := &dbt_cloud.Client{
		HostURL:    u,
		HTTPClient: server.Client(),
		AccountID:  1,
		MaxRetries: 1,
	}

	r := &databricksCredentialResource{client: client}

	var schemaResp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("unexpected schema error: %v", schemaResp.Diagnostics)
	}

	model := &DatabricksCredentialResourceModel{
		ID:                      types.StringValue("10:20"),
		CredentialID:            types.Int64Value(20),
		ProjectID:               types.Int64Value(10),
		TargetName:              types.StringValue("default"),
		Token:                   types.StringNull(),
		TokenWo:                 types.StringNull(),
		TokenWoVersion:          types.Int64Null(),
		Schema:                  types.StringValue("analytics"),
		Catalog:                 types.StringValue("main"),
		AdapterType:             types.StringValue("databricks"),
		SemanticLayerCredential: types.BoolValue(false),
	}

	state := tfsdk.State{Schema: schemaResp.Schema}
	if diags := state.Set(context.Background(), model); diags.HasError() {
		t.Fatalf("failed to build state fixture: %v", diags)
	}

	resp := &resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("Read failed on a 404 instead of removing the resource from state: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Fatalf("expected the resource to be removed from state after a 404")
	}
}

// TestRead_KeepsResourceInStateWhenItMayStillExist checks the other side of
// TestRead_404RemovesResourceFromState: when the API answer does not prove
// that the credential is gone, Read has to fail and leave the state alone.
// Removing the credential here would make the next plan create a duplicate
// and orphan the original.
func TestRead_KeepsResourceInStateWhenItMayStillExist(t *testing.T) {
	testCases := []struct {
		name        string
		statusCode  int
		contentType string
		body        string
	}{
		{
			name:        "404 caused by missing permissions",
			statusCode:  http.StatusNotFound,
			contentType: "application/json",
			body:        `{"status": {"code": 404, "is_success": false, "user_message": "The requested resource was not found. Please check that you have the proper permissions to view it."}}`,
		},
		{
			name:        "404 with a body that is not an API response",
			statusCode:  http.StatusNotFound,
			contentType: "text/html",
			body:        `<html><body><h1>404 Not Found</h1></body></html>`,
		},
		{
			name:        "400 bad request",
			statusCode:  http.StatusBadRequest,
			contentType: "application/json",
			body:        `{"status": {"code": 400, "is_success": false, "user_message": "bad request"}}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			u, err := url.Parse(server.URL)
			if err != nil {
				t.Fatalf("failed to parse test server URL: %v", err)
			}
			client := &dbt_cloud.Client{
				HostURL:    u,
				HTTPClient: server.Client(),
				AccountID:  1,
				MaxRetries: 1,
			}

			r := &databricksCredentialResource{client: client}

			var schemaResp resource.SchemaResponse
			r.Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
			if schemaResp.Diagnostics.HasError() {
				t.Fatalf("unexpected schema error: %v", schemaResp.Diagnostics)
			}

			model := &DatabricksCredentialResourceModel{
				ID:                      types.StringValue("10:20"),
				CredentialID:            types.Int64Value(20),
				ProjectID:               types.Int64Value(10),
				TargetName:              types.StringValue("default"),
				Token:                   types.StringNull(),
				TokenWo:                 types.StringNull(),
				TokenWoVersion:          types.Int64Null(),
				Schema:                  types.StringValue("analytics"),
				Catalog:                 types.StringValue("main"),
				AdapterType:             types.StringValue("databricks"),
				SemanticLayerCredential: types.BoolValue(false),
			}

			state := tfsdk.State{Schema: schemaResp.Schema}
			if diags := state.Set(context.Background(), model); diags.HasError() {
				t.Fatalf("failed to build state fixture: %v", diags)
			}

			resp := &resource.ReadResponse{State: state}
			r.Read(context.Background(), resource.ReadRequest{State: state}, resp)

			if !resp.Diagnostics.HasError() {
				t.Errorf("expected Read to fail, got diagnostics: %v", resp.Diagnostics)
			}
			if resp.State.Raw.IsNull() {
				t.Errorf("Read removed the credential from state although it may still exist")
			}
		})
	}
}
