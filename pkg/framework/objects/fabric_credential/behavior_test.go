package fabric_credential

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/framework/testhelpers"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const (
	testAccountID    = 1
	testProjectID    = 10
	testCredentialID = 20

	collectionPath = "/v3/accounts/1/projects/10/credentials/"
	itemPath       = "/v3/accounts/1/projects/10/credentials/20/"
)

func credentialResponse(authentication, user string) map[string]interface{} {
	return map[string]interface{}{
		"data": map[string]interface{}{
			"id":              testCredentialID,
			"account_id":      testAccountID,
			"project_id":      testProjectID,
			"adapter_version": "fabric_v0",
			"unencrypted_credential_details": map[string]interface{}{
				"authentication": authentication,
				"user":           user,
				"schema":         "analytics",
			},
		},
		"status": map[string]interface{}{"code": 200, "is_success": true},
	}
}

func staticHandler(status int, body interface{}) testhelpers.MockEndpointHandler {
	return func(r *http.Request) (int, interface{}, error) {
		return status, body, nil
	}
}

func newTestResource(
	t *testing.T,
	handlers map[string]testhelpers.MockEndpointHandler,
) (*fabricCredentialResource, *testhelpers.MockServer) {
	t.Helper()

	server := testhelpers.SetupMockServer(t, handlers)
	t.Cleanup(server.Close)

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("failed to parse test server URL: %v", err)
	}

	return &fabricCredentialResource{client: &dbt_cloud.Client{
		HostURL:    u,
		HTTPClient: server.Client(),
		AccountID:  testAccountID,
		MaxRetries: 1,
	}}, server
}

func baseModel(authentication types.String, user string) FabricCredentialResourceModel {
	return FabricCredentialResourceModel{
		ID:                    types.StringUnknown(),
		CredentialID:          types.Int64Unknown(),
		Authentication:        authentication,
		ProjectID:             types.Int64Value(testProjectID),
		User:                  types.StringValue(user),
		Password:              types.StringValue(""),
		PasswordWo:            types.StringNull(),
		PasswordWoVersion:     types.Int64Null(),
		TenantId:              types.StringValue(""),
		ClientId:              types.StringValue(""),
		ClientSecret:          types.StringValue(""),
		ClientSecretWo:        types.StringNull(),
		ClientSecretWoVersion: types.Int64Null(),
		Schema:                types.StringValue("analytics"),
		SchemaAuthorization:   types.StringValue(""),
		AdapterType:           types.StringValue("fabric"),
	}
}

func resourceSchemaFor(t *testing.T, r *fabricCredentialResource) resource.SchemaResponse {
	t.Helper()
	var resp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected schema error: %v", resp.Diagnostics)
	}
	return resp
}

func planFor(t *testing.T, s resource.SchemaResponse, m FabricCredentialResourceModel) tfsdk.Plan {
	t.Helper()
	plan := tfsdk.Plan{Schema: s.Schema}
	if diags := plan.Set(context.Background(), &m); diags.HasError() {
		t.Fatalf("failed to build plan fixture: %v", diags)
	}
	return plan
}

func configFor(t *testing.T, s resource.SchemaResponse, m FabricCredentialResourceModel) tfsdk.Config {
	t.Helper()
	state := tfsdk.State{Schema: s.Schema}
	if diags := state.Set(context.Background(), &m); diags.HasError() {
		t.Fatalf("failed to build config fixture: %v", diags)
	}
	return tfsdk.Config{Schema: s.Schema, Raw: state.Raw}
}

func stateFor(t *testing.T, s resource.SchemaResponse, m FabricCredentialResourceModel) tfsdk.State {
	t.Helper()
	state := tfsdk.State{Schema: s.Schema}
	if diags := state.Set(context.Background(), &m); diags.HasError() {
		t.Fatalf("failed to build state fixture: %v", diags)
	}
	return state
}

func emptyState(s resource.SchemaResponse) tfsdk.State {
	return tfsdk.State{
		Schema: s.Schema,
		Raw:    tftypes.NewValue(s.Schema.Type().TerraformType(context.Background()), nil),
	}
}

// sentField reads credential_details.fields.<name>.value from the captured request body.
func sentField(t *testing.T, call *testhelpers.CapturedCall, name string) interface{} {
	t.Helper()
	body := call.BodyAsMap(t)
	details, _ := body["credential_details"].(map[string]interface{})
	fields, _ := details["fields"].(map[string]interface{})
	field, ok := fields[name].(map[string]interface{})
	if !ok {
		t.Fatalf("field %q missing from request body: %s", name, string(call.Body))
	}
	return field["value"]
}

func readModel(t *testing.T, state tfsdk.State) FabricCredentialResourceModel {
	t.Helper()
	var m FabricCredentialResourceModel
	if diags := state.Get(context.Background(), &m); diags.HasError() {
		t.Fatalf("failed to read state: %v", diags)
	}
	return m
}

func TestCreate_SendsExternalOAuthAndStoresIt(t *testing.T) {
	r, server := newTestResource(t, map[string]testhelpers.MockEndpointHandler{
		"POST " + collectionPath: staticHandler(http.StatusCreated, credentialResponse("external_oauth", "")),
	})
	s := resourceSchemaFor(t, r)
	m := baseModel(types.StringValue("external_oauth"), "")
	// the user, secrets and service principal fields are not set with external_oauth
	m.Password, m.TenantId, m.ClientId, m.ClientSecret = types.StringValue(""), types.StringValue(""), types.StringValue(""), types.StringValue("")

	resp := &resource.CreateResponse{State: emptyState(s)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, s, m), Config: configFor(t, s, m)}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected error: %v", resp.Diagnostics)
	}

	calls := server.GetCapturedCalls(collectionPath)
	if len(calls) != 1 {
		t.Fatalf("expected one create call, got %d", len(calls))
	}
	if got := sentField(t, calls[0], "authentication"); got != "external_oauth" {
		t.Errorf("authentication sent = %v, want external_oauth", got)
	}
	for _, field := range []string{"user", "password", "tenant_id", "client_id", "client_secret"} {
		if got := sentField(t, calls[0], field); got != "" {
			t.Errorf("%s sent = %v, want empty", field, got)
		}
	}

	got := readModel(t, resp.State)
	if got.Authentication.ValueString() != "external_oauth" || got.CredentialID.ValueInt64() != testCredentialID {
		t.Errorf("unexpected state: authentication=%s credential_id=%d", got.Authentication.ValueString(), got.CredentialID.ValueInt64())
	}
}

func TestCreate_InfersAuthenticationFromUser(t *testing.T) {
	tests := []struct {
		name string
		user string
		want string
	}{
		{"with a user", "someone", "ActiveDirectoryPassword"},
		{"without a user", "", "ServicePrincipal"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, server := newTestResource(t, map[string]testhelpers.MockEndpointHandler{
				"POST " + collectionPath: staticHandler(http.StatusCreated, credentialResponse(tt.want, tt.user)),
			})
			s := resourceSchemaFor(t, r)
			m := baseModel(types.StringUnknown(), tt.user)

			resp := &resource.CreateResponse{State: emptyState(s)}
			r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, s, m), Config: configFor(t, s, m)}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", resp.Diagnostics)
			}

			calls := server.GetCapturedCalls(collectionPath)
			if got := sentField(t, calls[0], "authentication"); got != tt.want {
				t.Errorf("authentication sent = %v, want %s", got, tt.want)
			}
			if got := readModel(t, resp.State).Authentication.ValueString(); got != tt.want {
				t.Errorf("authentication in state = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestUpdate_SwitchesFromExternalOAuthToInferredAuthentication(t *testing.T) {
	r, server := newTestResource(t, map[string]testhelpers.MockEndpointHandler{
		"POST " + itemPath: staticHandler(http.StatusOK, credentialResponse("ServicePrincipal", "")),
	})
	s := resourceSchemaFor(t, r)

	prior := baseModel(types.StringValue("external_oauth"), "")
	prior.ID = types.StringValue("10:20")
	prior.CredentialID = types.Int64Value(testCredentialID)

	// the config dropped authentication and now sets service principal fields
	next := baseModel(types.StringUnknown(), "")
	next.ID = prior.ID
	next.CredentialID = prior.CredentialID
	next.TenantId, next.ClientId, next.ClientSecret = types.StringValue("tenant"), types.StringValue("client"), types.StringValue("secret")

	resp := &resource.UpdateResponse{State: stateFor(t, s, prior)}
	r.Update(context.Background(), resource.UpdateRequest{
		Plan:   planFor(t, s, next),
		Config: configFor(t, s, next),
		State:  stateFor(t, s, prior),
	}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected error: %v", resp.Diagnostics)
	}

	calls := server.GetCapturedCalls(itemPath)
	if len(calls) != 1 {
		t.Fatalf("expected one update call, got %d", len(calls))
	}
	if got := sentField(t, calls[0], "authentication"); got != "ServicePrincipal" {
		t.Errorf("authentication sent = %v, want ServicePrincipal", got)
	}
	if got := sentField(t, calls[0], "tenant_id"); got != "tenant" {
		t.Errorf("tenant_id sent = %v, want tenant", got)
	}
	if got := readModel(t, resp.State).Authentication.ValueString(); got != "ServicePrincipal" {
		t.Errorf("authentication in state = %s, want ServicePrincipal", got)
	}
}

func TestUpdate_KeepsExternalOAuthWhenConfigured(t *testing.T) {
	r, server := newTestResource(t, map[string]testhelpers.MockEndpointHandler{
		"POST " + itemPath: staticHandler(http.StatusOK, credentialResponse("external_oauth", "")),
	})
	s := resourceSchemaFor(t, r)

	m := baseModel(types.StringValue("external_oauth"), "")
	m.ID = types.StringValue("10:20")
	m.CredentialID = types.Int64Value(testCredentialID)
	m.Schema = types.StringValue("other_schema")

	resp := &resource.UpdateResponse{State: stateFor(t, s, m)}
	r.Update(context.Background(), resource.UpdateRequest{
		Plan:   planFor(t, s, m),
		Config: configFor(t, s, m),
		State:  stateFor(t, s, m),
	}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected error: %v", resp.Diagnostics)
	}

	if got := sentField(t, server.GetCapturedCalls(itemPath)[0], "authentication"); got != "external_oauth" {
		t.Errorf("authentication sent = %v, want external_oauth", got)
	}
	if got := sentField(t, server.GetCapturedCalls(itemPath)[0], "schema"); got != "other_schema" {
		t.Errorf("schema sent = %v, want other_schema", got)
	}
}

func TestRead_AuthenticationFromAPI(t *testing.T) {
	tests := []struct {
		name     string
		api      string
		previous string
		want     string
	}{
		{"takes the value from the API", "external_oauth", "ServicePrincipal", "external_oauth"},
		{"keeps the state when the API value is empty", "", "ServicePrincipal", "ServicePrincipal"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := newTestResource(t, map[string]testhelpers.MockEndpointHandler{
				"GET " + itemPath: staticHandler(http.StatusOK, credentialResponse(tt.api, "")),
			})
			s := resourceSchemaFor(t, r)

			m := baseModel(types.StringValue(tt.previous), "")
			m.ID = types.StringValue("10:20")
			m.CredentialID = types.Int64Value(testCredentialID)

			resp := &resource.ReadResponse{State: stateFor(t, s, m)}
			r.Read(context.Background(), resource.ReadRequest{State: stateFor(t, s, m)}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", resp.Diagnostics)
			}

			if got := readModel(t, resp.State).Authentication.ValueString(); got != tt.want {
				t.Errorf("authentication in state = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestImportState_Authentication(t *testing.T) {
	tests := []struct {
		name string
		api  string
		user string
		want string
	}{
		{"external_oauth is kept", "external_oauth", "", "external_oauth"},
		{"empty with a user is inferred as Active Directory", "", "someone", "ActiveDirectoryPassword"},
		{"empty without a user is inferred as service principal", "", "", "ServicePrincipal"},
		{"a value from the API wins over the user", "ServicePrincipal", "someone", "ServicePrincipal"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := newTestResource(t, map[string]testhelpers.MockEndpointHandler{
				"GET " + itemPath: staticHandler(http.StatusOK, credentialResponse(tt.api, tt.user)),
			})
			s := resourceSchemaFor(t, r)

			resp := &resource.ImportStateResponse{State: emptyState(s)}
			r.ImportState(context.Background(), resource.ImportStateRequest{ID: "10:20"}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", resp.Diagnostics)
			}

			if got := readModel(t, resp.State).Authentication.ValueString(); got != tt.want {
				t.Errorf("authentication in state = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestInferAuthenticationModifier(t *testing.T) {
	tests := []struct {
		name   string
		config types.String
		user   types.String
		want   types.String
	}{
		{"removed with a user", types.StringNull(), types.StringValue("someone"), types.StringValue("ActiveDirectoryPassword")},
		{"removed without a user", types.StringNull(), types.StringValue(""), types.StringValue("ServicePrincipal")},
		{"explicit external_oauth is kept", types.StringValue("external_oauth"), types.StringValue(""), types.StringValue("external_oauth")},
		{"explicit value is kept with a user", types.StringValue("ServicePrincipal"), types.StringValue("someone"), types.StringValue("ServicePrincipal")},
		{"unknown user leaves it unknown", types.StringNull(), types.StringUnknown(), types.StringUnknown()},
	}

	r := &fabricCredentialResource{}
	s := resourceSchemaFor(t, r)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// what the framework hands the modifier: the plan value is the state value for a removed attribute
			planned := baseModel(types.StringValue("external_oauth"), "")
			planned.User = tt.user

			req := planmodifier.StringRequest{
				Path:        path.Root("authentication"),
				ConfigValue: tt.config,
				Plan:        planFor(t, s, planned),
				PlanValue:   types.StringValue("external_oauth"),
			}
			resp := &planmodifier.StringResponse{PlanValue: req.PlanValue}

			inferAuthenticationModifier{}.PlanModifyString(context.Background(), req, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", resp.Diagnostics)
			}

			// an explicit value leaves the plan value untouched, which the framework sets to the config value
			want := tt.want
			if !tt.config.IsNull() {
				want = types.StringValue("external_oauth")
			}
			if !resp.PlanValue.Equal(want) {
				t.Errorf("plan value = %s, want %s", resp.PlanValue, want)
			}
		})
	}
}
