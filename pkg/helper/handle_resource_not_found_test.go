package helper_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/helper"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestHandleResourceNotFound checks that only a "not found" from the API
// removes the resource from state.
func TestHandleResourceNotFound(t *testing.T) {
	testCases := []struct {
		name        string
		statusCode  int
		contentType string
		body        string
		wantRemoved bool
	}{
		{
			name:        "404 from the API for a deleted resource",
			statusCode:  http.StatusNotFound,
			contentType: "application/json",
			body:        `{"status": {"code": 404, "is_success": false, "user_message": "not found"}}`,
			wantRemoved: true,
		},
		{
			// The getter reports an inactive service token as not found.
			name:        "200 with a soft-deleted resource",
			statusCode:  http.StatusOK,
			contentType: "application/json",
			body:        `{"data": {"id": 42, "state": 2}, "status": {"code": 200, "is_success": true}}`,
			wantRemoved: true,
		},
		{
			// A user who cannot see a resource is allowed to create a new one.
			name:        "404 from the API that mentions permissions",
			statusCode:  http.StatusNotFound,
			contentType: "application/json",
			body:        `{"status": {"code": 404, "is_success": false, "user_message": "The requested resource was not found. Please check that you have the proper permissions."}}`,
			wantRemoved: true,
		},
		{
			name:        "404 with a body that is not an API response",
			statusCode:  http.StatusNotFound,
			contentType: "text/html",
			body:        `<html><body><h1>404 Not Found</h1></body></html>`,
			wantRemoved: false,
		},
		{
			name:        "400 bad request",
			statusCode:  http.StatusBadRequest,
			contentType: "application/json",
			body:        `{"status": {"code": 400, "is_success": false, "user_message": "bad request"}}`,
			wantRemoved: false,
		},
		{
			name:        "500 internal server error",
			statusCode:  http.StatusInternalServerError,
			contentType: "application/json",
			body:        `{"status": {"code": 500, "is_success": false, "user_message": "boom"}}`,
			wantRemoved: false,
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

			_, readErr := client.GetServiceToken(42)
			if readErr == nil {
				t.Fatalf("expected the client to return an error for status %d", tc.statusCode)
			}

			ctx := context.Background()
			state := newPopulatedState(ctx, t)
			var diags diag.Diagnostics

			handled := helper.HandleResourceNotFound(ctx, readErr, &diags, &state, "service token")

			if handled != tc.wantRemoved {
				t.Errorf("HandleResourceNotFound returned %t, want %t (client error: %v)", handled, tc.wantRemoved, readErr)
			}
			if removed := state.Raw.IsNull(); removed != tc.wantRemoved {
				t.Errorf("resource removed from state = %t, want %t (client error: %v)", removed, tc.wantRemoved, readErr)
			}
			if warned := diags.WarningsCount() > 0; warned != tc.wantRemoved {
				t.Errorf("\"removed from the state\" warning added = %t, want %t", warned, tc.wantRemoved)
			}
			if diags.HasError() {
				t.Errorf("HandleResourceNotFound must not add error diagnostics itself, got: %v", diags)
			}
		})
	}
}

// newPopulatedState returns a state that holds one resource.
func newPopulatedState(ctx context.Context, t *testing.T) tfsdk.State {
	t.Helper()

	state := tfsdk.State{
		Schema: schema.Schema{
			Attributes: map[string]schema.Attribute{
				"id": schema.StringAttribute{Computed: true},
			},
		},
	}
	model := struct {
		ID types.String `tfsdk:"id"`
	}{
		ID: types.StringValue("42"),
	}
	if diags := state.Set(ctx, &model); diags.HasError() {
		t.Fatalf("failed to build state fixture: %v", diags)
	}
	if state.Raw.IsNull() {
		t.Fatalf("state fixture is empty")
	}
	return state
}
