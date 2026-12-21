package environment

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The tests in this file pin what the environment resource and data sources send to the
// API and what they store in state. They describe the behaviour as it is, including its
// quirks, so that a refactor that changes any of it fails here.

type apiCall struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

// newFakeAPI starts a server that records every call and answers with what respond returns.
func newFakeAPI(t *testing.T, respond func(call apiCall) (int, any)) (*dbt_cloud.Client, *[]apiCall) {
	t.Helper()
	calls := &[]apiCall{}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := apiCall{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("failed to read request body: %v", err)
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &call.Body); err != nil {
				t.Errorf("request body is not a JSON object: %s", raw)
			}
		}
		*calls = append(*calls, call)

		status, payload := respond(call)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if err := json.NewEncoder(w).Encode(payload); err != nil {
			t.Errorf("failed to write response: %v", err)
		}
	}))
	t.Cleanup(server.Close)

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("failed to parse test server URL: %v", err)
	}
	return &dbt_cloud.Client{
		HostURL:    u,
		HTTPClient: server.Client(),
		AccountID:  1,
		MaxRetries: 1,
	}, calls
}

func okEnvelope(data any) map[string]any {
	return map[string]any{
		"data":   data,
		"status": map[string]any{"code": 200, "is_success": true},
	}
}

// apiEnvironment is an environment as the API returns it, with the given fields replaced.
func apiEnvironment(overrides map[string]any) map[string]any {
	env := map[string]any{
		"id":                         456,
		"account_id":                 1,
		"project_id":                 123,
		"name":                       "test-env",
		"dbt_version":                "latest",
		"type":                       "deployment",
		"use_custom_branch":          false,
		"custom_branch":              nil,
		"state":                      1,
		"credentials_id":             nil,
		"connection_id":              nil,
		"extended_attributes_id":     nil,
		"deployment_type":            nil,
		"primary_profile_id":         nil,
		"enable_model_query_history": false,
		"enable_dbt_state":           false,
	}
	for key, value := range overrides {
		env[key] = value
	}
	return env
}

// storedModel is an environment as it is stored in state, with the given changes applied.
func storedModel(changes ...func(*EnvironmentResourceModel)) EnvironmentResourceModel {
	model := EnvironmentResourceModel{
		ID:                      types.StringValue("123:456"),
		EnvironmentID:           types.Int64Value(456),
		ProjectID:               types.Int64Value(123),
		CredentialID:            types.Int64Null(),
		IsActive:                types.BoolValue(true),
		Name:                    types.StringValue("test-env"),
		DbtVersion:              types.StringValue("latest"),
		Type:                    types.StringValue("deployment"),
		UseCustomBranch:         types.BoolValue(false),
		CustomBranch:            types.StringNull(),
		DeploymentType:          types.StringNull(),
		ExtendedAttributesID:    types.Int64Null(),
		ConnectionID:            types.Int64Null(),
		EnableModelQueryHistory: types.BoolValue(false),
		EnableDbtState:          types.BoolValue(false),
		PrimaryProfileID:        types.Int64Null(),
		ConnectionProfiles:      nullConnectionProfiles(),
	}
	for _, change := range changes {
		change(&model)
	}
	return model
}

// plannedCreateModel is the plan of a new environment: the ids are not known yet.
func plannedCreateModel(changes ...func(*EnvironmentResourceModel)) EnvironmentResourceModel {
	model := storedModel(func(m *EnvironmentResourceModel) {
		m.ID = types.StringUnknown()
		m.EnvironmentID = types.Int64Unknown()
		m.CredentialID = types.Int64Unknown()
		m.ExtendedAttributesID = types.Int64Unknown()
		m.ConnectionID = types.Int64Unknown()
	})
	for _, change := range changes {
		change(&model)
	}
	return model
}

func resourceUnderTest(t *testing.T, client *dbt_cloud.Client) (*environmentResource, resource.SchemaResponse) {
	t.Helper()
	r := &environmentResource{client: client}
	var schemaResp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("unexpected schema error: %v", schemaResp.Diagnostics)
	}
	return r, schemaResp
}

func stateOf(t *testing.T, schemaResp resource.SchemaResponse, model EnvironmentResourceModel) tfsdk.State {
	t.Helper()
	state := tfsdk.State{Schema: schemaResp.Schema}
	if diags := state.Set(context.Background(), &model); diags.HasError() {
		t.Fatalf("failed to build state fixture: %v", diags)
	}
	return state
}

func planOf(t *testing.T, schemaResp resource.SchemaResponse, model EnvironmentResourceModel) tfsdk.Plan {
	t.Helper()
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(context.Background(), &model); diags.HasError() {
		t.Fatalf("failed to build plan fixture: %v", diags)
	}
	return plan
}

func modelIn(t *testing.T, state tfsdk.State) EnvironmentResourceModel {
	t.Helper()
	var model EnvironmentResourceModel
	if diags := state.Get(context.Background(), &model); diags.HasError() {
		t.Fatalf("failed to read state: %v", diags)
	}
	return model
}

// assertSameModel compares two models of the same struct type field by field.
func assertSameModel(t *testing.T, got, want any) {
	t.Helper()
	gotValue, wantValue := reflect.ValueOf(got), reflect.ValueOf(want)
	for i := 0; i < gotValue.NumField(); i++ {
		gotField, isAttr := gotValue.Field(i).Interface().(attr.Value)
		if !isAttr {
			t.Fatalf("field %s is not a Terraform value", gotValue.Type().Field(i).Name)
		}
		wantField := wantValue.Field(i).Interface().(attr.Value)
		if !gotField.Equal(wantField) {
			t.Errorf("%s = %s, want %s", gotValue.Type().Field(i).Name, gotField, wantField)
		}
	}
}

// assertBody checks every key of a request body. The nested project object is always sent
// and never meaningful, so it is only checked for presence.
func assertBody(t *testing.T, body map[string]any, want map[string]any) {
	t.Helper()
	if _, sent := body["project"]; !sent {
		t.Errorf("body has no project key")
	}

	gotKeys := []string{}
	for key := range body {
		if key != "project" {
			gotKeys = append(gotKeys, key)
		}
	}
	wantKeys := []string{}
	for key := range want {
		wantKeys = append(wantKeys, key)
	}
	sort.Strings(gotKeys)
	sort.Strings(wantKeys)
	if !reflect.DeepEqual(gotKeys, wantKeys) {
		t.Errorf("body keys = %v, want %v", gotKeys, wantKeys)
	}
	for key, wantValue := range want {
		if gotValue, sent := body[key]; sent && !reflect.DeepEqual(gotValue, wantValue) {
			t.Errorf("body[%q] = %#v, want %#v", key, gotValue, wantValue)
		}
	}
}

// createBody is what Create sends for plannedCreateModel(), with the given keys replaced.
// A nil value in overrides stands for JSON null; use absent to drop a key.
func createBody(overrides map[string]any) map[string]any {
	body := map[string]any{
		"state":                        float64(1),
		"account_id":                   float64(1),
		"project_id":                   float64(123),
		"name":                         "test-env",
		"dbt_version":                  "latest",
		"type":                         "deployment",
		"use_custom_branch":            false,
		"custom_branch":                nil,
		"supports_docs":                false,
		"created_at":                   nil,
		"updated_at":                   nil,
		"jobs":                         nil,
		"credentials":                  nil,
		"custom_environment_variables": nil,
		"enable_dbt_state":             false,
	}
	for key, value := range overrides {
		body[key] = value
	}
	return body
}

func TestCreate_Characterization(t *testing.T) {
	testCases := []struct {
		name      string
		plan      EnvironmentResourceModel
		created   map[string]any
		wantBody  map[string]any
		wantState EnvironmentResourceModel
	}{
		{
			name: "no profile: the profile the API creates is not stored",
			plan: plannedCreateModel(),
			created: apiEnvironment(map[string]any{
				"credentials_id":     7,
				"connection_id":      0,
				"primary_profile_id": 99,
			}),
			wantBody: createBody(nil),
			wantState: storedModel(func(m *EnvironmentResourceModel) {
				m.CredentialID = types.Int64Value(7)
			}),
		},
		{
			name: "primary profile: connection, credential and extended attributes come from the API",
			plan: plannedCreateModel(func(m *EnvironmentResourceModel) {
				m.PrimaryProfileID = types.Int64Value(55)
			}),
			created: apiEnvironment(map[string]any{
				"credentials_id":         22,
				"connection_id":          11,
				"extended_attributes_id": 33,
				"primary_profile_id":     55,
			}),
			wantBody: createBody(map[string]any{"primary_profile_id": float64(55)}),
			wantState: storedModel(func(m *EnvironmentResourceModel) {
				m.CredentialID = types.Int64Value(22)
				m.ConnectionID = types.Int64Value(11)
				m.ExtendedAttributesID = types.Int64Value(33)
				m.PrimaryProfileID = types.Int64Value(55)
			}),
		},
		{
			name: "unknown primary profile is stored as null",
			plan: plannedCreateModel(func(m *EnvironmentResourceModel) {
				m.PrimaryProfileID = types.Int64Unknown()
			}),
			created:   apiEnvironment(map[string]any{"primary_profile_id": 99}),
			wantBody:  createBody(nil),
			wantState: storedModel(),
		},
		{
			name: "every field configured directly",
			plan: plannedCreateModel(func(m *EnvironmentResourceModel) {
				m.IsActive = types.BoolValue(false)
				m.CredentialID = types.Int64Value(22)
				m.ConnectionID = types.Int64Value(11)
				m.ExtendedAttributesID = types.Int64Value(33)
				m.UseCustomBranch = types.BoolValue(true)
				m.CustomBranch = types.StringValue("main")
				m.DeploymentType = types.StringValue("production")
				m.EnableModelQueryHistory = types.BoolValue(true)
				m.EnableDbtState = types.BoolValue(true)
				m.DbtVersion = types.StringValue("v2-stable")
			}),
			created: apiEnvironment(map[string]any{
				"state":                      2,
				"credentials_id":             22,
				"connection_id":              11,
				"extended_attributes_id":     33,
				"use_custom_branch":          true,
				"custom_branch":              "main",
				"deployment_type":            "production",
				"enable_model_query_history": true,
				"enable_dbt_state":           true,
				"dbt_version":                "v2-stable",
				"primary_profile_id":         99,
			}),
			wantBody: createBody(map[string]any{
				"state":                      float64(2),
				"credentials_id":             float64(22),
				"connection_id":              float64(11),
				"extended_attributes_id":     float64(33),
				"use_custom_branch":          true,
				"custom_branch":              "main",
				"deployment_type":            "production",
				"enable_model_query_history": true,
				"enable_dbt_state":           true,
				"dbt_version":                "v2-stable",
			}),
			wantState: storedModel(func(m *EnvironmentResourceModel) {
				m.IsActive = types.BoolValue(false)
				m.CredentialID = types.Int64Value(22)
				m.ConnectionID = types.Int64Value(11)
				m.ExtendedAttributesID = types.Int64Value(33)
				m.UseCustomBranch = types.BoolValue(true)
				m.CustomBranch = types.StringValue("main")
				m.DeploymentType = types.StringValue("production")
				m.EnableModelQueryHistory = types.BoolValue(true)
				m.EnableDbtState = types.BoolValue(true)
				m.DbtVersion = types.StringValue("v2-stable")
			}),
		},
		{
			name: "empty deployment type is not sent and stays empty in state",
			plan: plannedCreateModel(func(m *EnvironmentResourceModel) {
				m.DeploymentType = types.StringValue("")
			}),
			created:  apiEnvironment(nil),
			wantBody: createBody(nil),
			wantState: storedModel(func(m *EnvironmentResourceModel) {
				m.DeploymentType = types.StringValue("")
			}),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
				return 201, okEnvelope(tc.created)
			})
			r, schemaResp := resourceUnderTest(t, client)

			resp := &resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
			r.Create(context.Background(), resource.CreateRequest{Plan: planOf(t, schemaResp, tc.plan)}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("Create failed: %v", resp.Diagnostics)
			}

			if len(*calls) != 1 {
				t.Fatalf("made %d API calls, want 1: %+v", len(*calls), *calls)
			}
			call := (*calls)[0]
			if call.Method != http.MethodPost || call.Path != "/v3/accounts/1/projects/123/environments/" {
				t.Errorf("called %s %s, want POST /v3/accounts/1/projects/123/environments/", call.Method, call.Path)
			}
			assertBody(t, call.Body, tc.wantBody)
			assertSameModel(t, modelIn(t, resp.State), tc.wantState)
		})
	}
}

func TestCreate_Characterization_APIErrorLeavesNoState(t *testing.T) {
	client, _ := newFakeAPI(t, func(call apiCall) (int, any) {
		return 400, map[string]any{"status": map[string]any{"code": 400, "user_message": "nope"}}
	})
	r, schemaResp := resourceUnderTest(t, client)

	resp := &resource.CreateResponse{State: tfsdk.State{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(schemaResp.Schema.Type().TerraformType(context.Background()), nil),
	}}
	r.Create(context.Background(), resource.CreateRequest{Plan: planOf(t, schemaResp, plannedCreateModel())}, resp)

	if !resp.Diagnostics.HasError() {
		t.Fatalf("Create succeeded on an API error")
	}
	if !resp.State.Raw.IsNull() {
		t.Errorf("Create wrote state on an API error: %s", resp.State.Raw)
	}
}

// updateBody is what Update sends when nothing but the given keys differ from currentAPIEnvironment.
func updateBody(overrides map[string]any, absent ...string) map[string]any {
	body := map[string]any{
		"id":                           float64(456),
		"state":                        float64(1),
		"account_id":                   float64(1),
		"project_id":                   float64(123),
		"credentials_id":               float64(22),
		"name":                         "test-env",
		"dbt_version":                  "latest",
		"type":                         "deployment",
		"use_custom_branch":            false,
		"custom_branch":                nil,
		"supports_docs":                false,
		"created_at":                   nil,
		"updated_at":                   nil,
		"jobs":                         nil,
		"credentials":                  nil,
		"custom_environment_variables": nil,
		"deployment_type":              "production",
		"extended_attributes_id":       float64(33),
		"connection_id":                float64(11),
		"enable_dbt_state":             false,
		"primary_profile_id":           float64(55),
	}
	for key, value := range overrides {
		body[key] = value
	}
	for _, key := range absent {
		delete(body, key)
	}
	return body
}

func TestUpdate_Characterization(t *testing.T) {
	// What the API holds before every update below.
	current := apiEnvironment(map[string]any{
		"credentials_id":         22,
		"connection_id":          11,
		"extended_attributes_id": 33,
		"deployment_type":        "production",
		"primary_profile_id":     55,
	})
	// The state that matches it, for a config that sets the three ids directly.
	directState := func(changes ...func(*EnvironmentResourceModel)) EnvironmentResourceModel {
		return storedModel(append([]func(*EnvironmentResourceModel){func(m *EnvironmentResourceModel) {
			m.CredentialID = types.Int64Value(22)
			m.ConnectionID = types.Int64Value(11)
			m.ExtendedAttributesID = types.Int64Value(33)
			m.DeploymentType = types.StringValue("production")
		}}, changes...)...)
	}
	withProfile := func(m *EnvironmentResourceModel) {
		m.PrimaryProfileID = types.Int64Value(55)
	}

	testCases := []struct {
		name      string
		state     EnvironmentResourceModel
		plan      EnvironmentResourceModel
		updated   map[string]any
		wantBody  map[string]any
		wantState EnvironmentResourceModel
	}{
		{
			name:      "nothing changed: the environment is sent back as it was read",
			state:     directState(),
			plan:      directState(),
			updated:   current,
			wantBody:  updateBody(nil),
			wantState: directState(),
		},
		{
			name:  "credential and extended attributes removed",
			state: directState(),
			plan: directState(func(m *EnvironmentResourceModel) {
				m.CredentialID = types.Int64Null()
				m.ExtendedAttributesID = types.Int64Null()
			}),
			updated: apiEnvironment(map[string]any{
				"connection_id":      11,
				"deployment_type":    "production",
				"primary_profile_id": 55,
			}),
			wantBody: updateBody(nil, "credentials_id", "extended_attributes_id"),
			wantState: directState(func(m *EnvironmentResourceModel) {
				m.CredentialID = types.Int64Null()
				m.ExtendedAttributesID = types.Int64Null()
			}),
		},
		{
			name:  "unknown credential and extended attributes are left as the API has them",
			state: directState(),
			plan: directState(func(m *EnvironmentResourceModel) {
				m.CredentialID = types.Int64Unknown()
				m.ExtendedAttributesID = types.Int64Unknown()
				m.ConnectionID = types.Int64Unknown()
			}),
			updated:   current,
			wantBody:  updateBody(nil),
			wantState: directState(),
		},
		{
			name:  "connection removed from config is left as the API has it",
			state: directState(),
			plan: directState(func(m *EnvironmentResourceModel) {
				m.ConnectionID = types.Int64Null()
			}),
			updated:   current,
			wantBody:  updateBody(nil),
			wantState: directState(),
		},
		{
			name:  "ids changed",
			state: directState(),
			plan: directState(func(m *EnvironmentResourceModel) {
				m.CredentialID = types.Int64Value(23)
				m.ConnectionID = types.Int64Value(12)
				m.ExtendedAttributesID = types.Int64Value(34)
			}),
			updated: apiEnvironment(map[string]any{
				"credentials_id":         23,
				"connection_id":          12,
				"extended_attributes_id": 34,
				"deployment_type":        "production",
				"primary_profile_id":     55,
			}),
			wantBody: updateBody(map[string]any{
				"credentials_id":         float64(23),
				"connection_id":          float64(12),
				"extended_attributes_id": float64(34),
			}),
			wantState: directState(func(m *EnvironmentResourceModel) {
				m.CredentialID = types.Int64Value(23)
				m.ConnectionID = types.Int64Value(12)
				m.ExtendedAttributesID = types.Int64Value(34)
			}),
		},
		{
			name:  "plain fields changed",
			state: directState(),
			plan: directState(func(m *EnvironmentResourceModel) {
				m.Name = types.StringValue("renamed")
				m.DbtVersion = types.StringValue("v2-stable")
				m.UseCustomBranch = types.BoolValue(true)
				m.CustomBranch = types.StringValue("main")
				m.DeploymentType = types.StringValue("staging")
				m.EnableModelQueryHistory = types.BoolValue(true)
				m.EnableDbtState = types.BoolValue(true)
			}),
			updated: current,
			wantBody: updateBody(map[string]any{
				"name":                       "renamed",
				"dbt_version":                "v2-stable",
				"use_custom_branch":          true,
				"custom_branch":              "main",
				"deployment_type":            "staging",
				"enable_model_query_history": true,
				"enable_dbt_state":           true,
			}),
			wantState: directState(func(m *EnvironmentResourceModel) {
				m.Name = types.StringValue("renamed")
				m.DbtVersion = types.StringValue("v2-stable")
				m.UseCustomBranch = types.BoolValue(true)
				m.CustomBranch = types.StringValue("main")
				m.DeploymentType = types.StringValue("staging")
				m.EnableModelQueryHistory = types.BoolValue(true)
				m.EnableDbtState = types.BoolValue(true)
			}),
		},
		{
			name:  "deployment type emptied is not sent",
			state: directState(),
			plan: directState(func(m *EnvironmentResourceModel) {
				m.DeploymentType = types.StringValue("")
			}),
			updated:  current,
			wantBody: updateBody(nil, "deployment_type"),
			wantState: directState(func(m *EnvironmentResourceModel) {
				m.DeploymentType = types.StringValue("")
			}),
		},
		{
			name:  "deployment type removed is not sent",
			state: directState(),
			plan: directState(func(m *EnvironmentResourceModel) {
				m.DeploymentType = types.StringNull()
			}),
			updated:  current,
			wantBody: updateBody(nil, "deployment_type"),
			wantState: directState(func(m *EnvironmentResourceModel) {
				m.DeploymentType = types.StringNull()
			}),
		},
		{
			name:    "custom branch removed is sent as an empty string",
			state:   directState(func(m *EnvironmentResourceModel) { m.CustomBranch = types.StringValue("main") }),
			plan:    directState(),
			updated: current,
			wantBody: updateBody(map[string]any{
				"custom_branch": "",
			}),
			wantState: directState(),
		},
		{
			name:  "primary profile newly set: the ids come from the API",
			state: directState(),
			plan: storedModel(func(m *EnvironmentResourceModel) {
				m.DeploymentType = types.StringValue("production")
				m.CredentialID = types.Int64Unknown()
				m.ConnectionID = types.Int64Unknown()
				m.ExtendedAttributesID = types.Int64Unknown()
				m.PrimaryProfileID = types.Int64Value(56)
			}),
			updated: apiEnvironment(map[string]any{
				"credentials_id":     24,
				"connection_id":      13,
				"deployment_type":    "production",
				"primary_profile_id": 56,
			}),
			wantBody: updateBody(map[string]any{"primary_profile_id": float64(56)}),
			wantState: storedModel(func(m *EnvironmentResourceModel) {
				m.DeploymentType = types.StringValue("production")
				m.CredentialID = types.Int64Value(24)
				m.ConnectionID = types.Int64Value(13)
				m.PrimaryProfileID = types.Int64Value(56)
			}),
		},
		{
			name:      "primary profile removed: not sent, and null in state whatever the API answers",
			state:     directState(withProfile),
			plan:      directState(),
			updated:   current,
			wantBody:  updateBody(nil, "primary_profile_id"),
			wantState: directState(),
		},
		{
			name:      "primary profile unchanged",
			state:     directState(withProfile),
			plan:      directState(withProfile),
			updated:   current,
			wantBody:  updateBody(nil),
			wantState: directState(withProfile),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
				if call.Method == http.MethodGet {
					return 200, okEnvelope(current)
				}
				return 200, okEnvelope(tc.updated)
			})
			r, schemaResp := resourceUnderTest(t, client)

			state := stateOf(t, schemaResp, tc.state)
			resp := &resource.UpdateResponse{State: state}
			r.Update(context.Background(), resource.UpdateRequest{State: state, Plan: planOf(t, schemaResp, tc.plan)}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("Update failed: %v", resp.Diagnostics)
			}

			const path = "/v3/accounts/1/projects/123/environments/456/"
			if len(*calls) != 2 {
				t.Fatalf("made %d API calls, want 2: %+v", len(*calls), *calls)
			}
			if got := (*calls)[0]; got.Method != http.MethodGet || got.Path != path {
				t.Errorf("first call was %s %s, want GET %s", got.Method, got.Path, path)
			}
			update := (*calls)[1]
			if update.Method != http.MethodPost || update.Path != path {
				t.Errorf("second call was %s %s, want POST %s", update.Method, update.Path, path)
			}
			assertBody(t, update.Body, tc.wantBody)
			assertSameModel(t, modelIn(t, resp.State), tc.wantState)
		})
	}
}

func TestUpdate_Characterization_APIErrors(t *testing.T) {
	for _, failing := range []string{http.MethodGet, http.MethodPost} {
		t.Run(failing+" fails", func(t *testing.T) {
			client, _ := newFakeAPI(t, func(call apiCall) (int, any) {
				if call.Method == failing {
					return 400, map[string]any{"status": map[string]any{"code": 400, "user_message": "nope"}}
				}
				return 200, okEnvelope(apiEnvironment(nil))
			})
			r, schemaResp := resourceUnderTest(t, client)

			state := stateOf(t, schemaResp, storedModel())
			plan := planOf(t, schemaResp, storedModel(func(m *EnvironmentResourceModel) {
				m.Name = types.StringValue("renamed")
			}))
			resp := &resource.UpdateResponse{State: state}
			r.Update(context.Background(), resource.UpdateRequest{State: state, Plan: plan}, resp)

			if !resp.Diagnostics.HasError() {
				t.Fatalf("Update succeeded on an API error")
			}
			assertSameModel(t, modelIn(t, resp.State), storedModel())
		})
	}
}

func TestRead_Characterization(t *testing.T) {
	testCases := []struct {
		name      string
		state     EnvironmentResourceModel
		api       map[string]any
		wantState EnvironmentResourceModel
	}{
		{
			name:  "every field is refreshed from the API",
			state: storedModel(),
			api: apiEnvironment(map[string]any{
				"name":                       "renamed",
				"state":                      2,
				"dbt_version":                "v2-stable",
				"use_custom_branch":          true,
				"custom_branch":              "main",
				"deployment_type":            "staging",
				"credentials_id":             22,
				"connection_id":              11,
				"extended_attributes_id":     33,
				"enable_model_query_history": true,
				"enable_dbt_state":           true,
			}),
			wantState: storedModel(func(m *EnvironmentResourceModel) {
				m.Name = types.StringValue("renamed")
				m.IsActive = types.BoolValue(false)
				m.DbtVersion = types.StringValue("v2-stable")
				m.UseCustomBranch = types.BoolValue(true)
				m.CustomBranch = types.StringValue("main")
				m.DeploymentType = types.StringValue("staging")
				m.CredentialID = types.Int64Value(22)
				m.ConnectionID = types.Int64Value(11)
				m.ExtendedAttributesID = types.Int64Value(33)
				m.EnableModelQueryHistory = types.BoolValue(true)
				m.EnableDbtState = types.BoolValue(true)
			}),
		},
		{
			name: "ids the API no longer has become null",
			state: storedModel(func(m *EnvironmentResourceModel) {
				m.CredentialID = types.Int64Value(22)
				m.ConnectionID = types.Int64Value(11)
				m.ExtendedAttributesID = types.Int64Value(33)
			}),
			api:       apiEnvironment(nil),
			wantState: storedModel(),
		},
		{
			name: "connection id 0 means no connection",
			state: storedModel(func(m *EnvironmentResourceModel) {
				m.ConnectionID = types.Int64Value(11)
			}),
			api:       apiEnvironment(map[string]any{"connection_id": 0}),
			wantState: storedModel(),
		},
		{
			name:      "a primary profile that is not in state is not picked up",
			state:     storedModel(),
			api:       apiEnvironment(map[string]any{"primary_profile_id": 99}),
			wantState: storedModel(),
		},
		{
			name:  "a primary profile in state follows the API",
			state: storedModel(func(m *EnvironmentResourceModel) { m.PrimaryProfileID = types.Int64Value(55) }),
			api:   apiEnvironment(map[string]any{"primary_profile_id": 56}),
			wantState: storedModel(func(m *EnvironmentResourceModel) {
				m.PrimaryProfileID = types.Int64Value(56)
			}),
		},
		{
			name:      "a primary profile in state becomes null when the API has none",
			state:     storedModel(func(m *EnvironmentResourceModel) { m.PrimaryProfileID = types.Int64Value(55) }),
			api:       apiEnvironment(nil),
			wantState: storedModel(),
		},
		{
			name:  "an empty deployment type in state is kept when the API has none",
			state: storedModel(func(m *EnvironmentResourceModel) { m.DeploymentType = types.StringValue("") }),
			api:   apiEnvironment(nil),
			wantState: storedModel(func(m *EnvironmentResourceModel) {
				m.DeploymentType = types.StringValue("")
			}),
		},
		{
			name:      "a deployment type in state becomes null when the API has none",
			state:     storedModel(func(m *EnvironmentResourceModel) { m.DeploymentType = types.StringValue("production") }),
			api:       apiEnvironment(nil),
			wantState: storedModel(),
		},
		{
			name:  "a custom branch in state is kept when the API has none",
			state: storedModel(func(m *EnvironmentResourceModel) { m.CustomBranch = types.StringValue("main") }),
			api:   apiEnvironment(nil),
			wantState: storedModel(func(m *EnvironmentResourceModel) {
				m.CustomBranch = types.StringValue("main")
			}),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
				return 200, okEnvelope(tc.api)
			})
			r, schemaResp := resourceUnderTest(t, client)

			state := stateOf(t, schemaResp, tc.state)
			resp := &resource.ReadResponse{State: state}
			r.Read(context.Background(), resource.ReadRequest{State: state}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("Read failed: %v", resp.Diagnostics)
			}

			if len(*calls) != 1 {
				t.Fatalf("made %d API calls, want 1: %+v", len(*calls), *calls)
			}
			if got := (*calls)[0]; got.Method != http.MethodGet || got.Path != "/v3/accounts/1/projects/123/environments/456/" {
				t.Errorf("called %s %s, want GET /v3/accounts/1/projects/123/environments/456/", got.Method, got.Path)
			}
			assertSameModel(t, modelIn(t, resp.State), tc.wantState)
		})
	}
}

func TestRead_Characterization_APIErrorKeepsState(t *testing.T) {
	client, _ := newFakeAPI(t, func(call apiCall) (int, any) {
		return 500, map[string]any{"status": map[string]any{"code": 500}}
	})
	r, schemaResp := resourceUnderTest(t, client)

	state := stateOf(t, schemaResp, storedModel())
	resp := &resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, resp)

	if !resp.Diagnostics.HasError() {
		t.Fatalf("Read succeeded on an API error")
	}
	assertSameModel(t, modelIn(t, resp.State), storedModel())
}

func TestDelete_Characterization(t *testing.T) {
	client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
		return 200, okEnvelope(apiEnvironment(nil))
	})
	r, schemaResp := resourceUnderTest(t, client)

	state := stateOf(t, schemaResp, storedModel())
	resp := &resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Delete failed: %v", resp.Diagnostics)
	}

	if len(*calls) != 1 {
		t.Fatalf("made %d API calls, want 1: %+v", len(*calls), *calls)
	}
	if got := (*calls)[0]; got.Method != http.MethodDelete || got.Path != "/v3/accounts/1/projects/123/environments/456/" {
		t.Errorf("called %s %s, want DELETE /v3/accounts/1/projects/123/environments/456/", got.Method, got.Path)
	}
}

func TestDelete_Characterization_APIError(t *testing.T) {
	client, _ := newFakeAPI(t, func(call apiCall) (int, any) {
		return 500, map[string]any{"status": map[string]any{"code": 500}}
	})
	r, schemaResp := resourceUnderTest(t, client)

	state := stateOf(t, schemaResp, storedModel())
	resp := &resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("Delete succeeded on an API error")
	}
}

func TestImportState_Characterization(t *testing.T) {
	newEmptyState := func(schemaResp resource.SchemaResponse) tfsdk.State {
		return tfsdk.State{
			Schema: schemaResp.Schema,
			Raw:    tftypes.NewValue(schemaResp.Schema.Type().TerraformType(context.Background()), nil),
		}
	}

	t.Run("project_id:environment_id", func(t *testing.T) {
		r, schemaResp := resourceUnderTest(t, nil)
		resp := &resource.ImportStateResponse{State: newEmptyState(schemaResp)}
		r.ImportState(context.Background(), resource.ImportStateRequest{ID: "123:456"}, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("ImportState failed: %v", resp.Diagnostics)
		}

		got := modelIn(t, resp.State)
		if got.ID.ValueString() != "123:456" || got.ProjectID.ValueInt64() != 123 || got.EnvironmentID.ValueInt64() != 456 {
			t.Errorf("imported id=%s project_id=%s environment_id=%s", got.ID, got.ProjectID, got.EnvironmentID)
		}
		if !got.ConnectionID.IsNull() || !got.PrimaryProfileID.IsNull() {
			t.Errorf("imported connection_id=%s primary_profile_id=%s, want both null", got.ConnectionID, got.PrimaryProfileID)
		}
	})

	for _, id := range []string{"123", "123:456:789", "abc:456", "123:abc", ""} {
		t.Run("rejects "+id, func(t *testing.T) {
			r, schemaResp := resourceUnderTest(t, nil)
			resp := &resource.ImportStateResponse{State: newEmptyState(schemaResp)}
			r.ImportState(context.Background(), resource.ImportStateRequest{ID: id}, resp)
			if !resp.Diagnostics.HasError() {
				t.Fatalf("ImportState accepted %q", id)
			}
		})
	}
}

// fullAPIEnvironment has every field the data sources expose set to a distinct value.
func fullAPIEnvironment() map[string]any {
	return apiEnvironment(map[string]any{
		"name":                       "prod",
		"dbt_version":                "v2-stable",
		"use_custom_branch":          true,
		"custom_branch":              "main",
		"deployment_type":            "production",
		"credentials_id":             22,
		"connection_id":              11,
		"extended_attributes_id":     33,
		"primary_profile_id":         55,
		"enable_model_query_history": true,
		"enable_dbt_state":           true,
	})
}

func singleDataSourceConfig() *SingleEnvironmentDataSourceModel {
	return &SingleEnvironmentDataSourceModel{
		EnvironmentDataSourceModel: EnvironmentDataSourceModel{
			EnvironmentID: types.Int64Value(456),
			ProjectID:     types.Int64Value(123),
		},
		ConnectionProfiles: nullConnectionProfiles(),
	}
}

func TestDataSourceRead_Characterization(t *testing.T) {
	testCases := []struct {
		name string
		api  map[string]any
		want EnvironmentDataSourceModel
	}{
		{
			name: "every field set",
			api:  fullAPIEnvironment(),
			want: EnvironmentDataSourceModel{
				EnvironmentID:        types.Int64Value(456),
				ProjectID:            types.Int64Value(123),
				CredentialsID:        types.Int64Value(22),
				Name:                 types.StringValue("prod"),
				DbtVersion:           types.StringValue("v2-stable"),
				Type:                 types.StringValue("deployment"),
				UseCustomBranch:      types.BoolValue(true),
				CustomBranch:         types.StringValue("main"),
				DeploymentType:       types.StringValue("production"),
				ExtendedAttributesID: types.Int64Value(33),
				// The single data source never fills in connection_id.
				ConnectionID:            types.Int64Null(),
				EnableModelQueryHistory: types.BoolValue(true),
				EnableDbtState:          types.BoolValue(true),
				PrimaryProfileID:        types.Int64Value(55),
			},
		},
		{
			name: "optional fields missing",
			api:  apiEnvironment(map[string]any{"type": "development", "enable_dbt_state": nil}),
			want: EnvironmentDataSourceModel{
				EnvironmentID:           types.Int64Value(456),
				ProjectID:               types.Int64Value(123),
				CredentialsID:           types.Int64Null(),
				Name:                    types.StringValue("test-env"),
				DbtVersion:              types.StringValue("latest"),
				Type:                    types.StringValue("development"),
				UseCustomBranch:         types.BoolValue(false),
				CustomBranch:            types.StringNull(),
				DeploymentType:          types.StringNull(),
				ExtendedAttributesID:    types.Int64Null(),
				ConnectionID:            types.Int64Null(),
				EnableModelQueryHistory: types.BoolValue(false),
				EnableDbtState:          types.BoolNull(),
				PrimaryProfileID:        types.Int64Null(),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
				if strings.HasSuffix(call.Path, "/profile-bindings/") {
					// multi-adapter support is not enabled
					return 404, map[string]any{"status": map[string]any{"code": 404, "user_message": "Not found"}}
				}
				return 200, okEnvelope(tc.api)
			})
			d := &environmentDataSource{client: client}
			var schemaResp datasource.SchemaResponse
			d.Schema(context.Background(), datasource.SchemaRequest{}, &schemaResp)

			config := tfsdk.State{Schema: schemaResp.Schema}
			if diags := config.Set(context.Background(), singleDataSourceConfig()); diags.HasError() {
				t.Fatalf("failed to build config fixture: %v", diags)
			}

			resp := &datasource.ReadResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
			d.Read(context.Background(), datasource.ReadRequest{
				Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: config.Raw},
			}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("Read failed: %v", resp.Diagnostics)
			}

			if len(*calls) == 0 || (*calls)[0].Path != "/v3/accounts/1/projects/123/environments/456/" {
				t.Errorf("unexpected API calls: %+v", *calls)
			}
			var got SingleEnvironmentDataSourceModel
			if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
				t.Fatalf("failed to read state: %v", diags)
			}
			assertSameModel(t, got.EnvironmentDataSourceModel, tc.want)
			if !got.ConnectionProfiles.IsNull() {
				t.Errorf("connection_profiles = %s, want null", got.ConnectionProfiles)
			}
		})
	}
}

func TestDataSourceRead_Characterization_APIError(t *testing.T) {
	client, _ := newFakeAPI(t, func(call apiCall) (int, any) {
		return 404, map[string]any{"status": map[string]any{"code": 404, "user_message": "not found"}}
	})
	d := &environmentDataSource{client: client}
	var schemaResp datasource.SchemaResponse
	d.Schema(context.Background(), datasource.SchemaRequest{}, &schemaResp)

	config := tfsdk.State{Schema: schemaResp.Schema}
	if diags := config.Set(context.Background(), singleDataSourceConfig()); diags.HasError() {
		t.Fatalf("failed to build config fixture: %v", diags)
	}

	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	d.Read(context.Background(), datasource.ReadRequest{
		Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: config.Raw},
	}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("Read succeeded on an API error")
	}
}

func TestDataSourceAllRead_Characterization(t *testing.T) {
	testCases := []struct {
		name      string
		projectID types.Int64
		wantQuery string
	}{
		{name: "all projects", projectID: types.Int64Null(), wantQuery: ""},
		{name: "one project", projectID: types.Int64Value(123), wantQuery: "project_id=123"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
				return 200, map[string]any{
					"data": []any{
						fullAPIEnvironment(),
						apiEnvironment(map[string]any{"id": 457, "type": "development", "enable_dbt_state": nil}),
					},
					"extra": map[string]any{"pagination": map[string]any{"count": 2, "total_count": 2}},
				}
			})
			d := &environmentsDataSources{client: client}
			var schemaResp datasource.SchemaResponse
			d.Schema(context.Background(), datasource.SchemaRequest{}, &schemaResp)

			config := tfsdk.State{Schema: schemaResp.Schema}
			if diags := config.Set(context.Background(), &EnvironmentsDataSourceModel{
				ProjectID:    tc.projectID,
				Environments: nil,
			}); diags.HasError() {
				t.Fatalf("failed to build config fixture: %v", diags)
			}

			resp := &datasource.ReadResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
			d.Read(context.Background(), datasource.ReadRequest{
				Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: config.Raw},
			}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("Read failed: %v", resp.Diagnostics)
			}

			if len(*calls) != 1 || (*calls)[0].Path != "/v3/accounts/1/environments/" || (*calls)[0].Query != tc.wantQuery {
				t.Errorf("unexpected API calls: %+v", *calls)
			}

			var got EnvironmentsDataSourceModel
			if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
				t.Fatalf("failed to read state: %v", diags)
			}
			if !got.ProjectID.Equal(tc.projectID) {
				t.Errorf("project_id = %s, want %s", got.ProjectID, tc.projectID)
			}
			if len(got.Environments) != 2 {
				t.Fatalf("got %d environments, want 2", len(got.Environments))
			}
			byID := map[int64]EnvironmentDataSourceModel{}
			for _, env := range got.Environments {
				byID[env.EnvironmentID.ValueInt64()] = env
			}

			assertSameModel(t, byID[456], EnvironmentDataSourceModel{
				EnvironmentID:        types.Int64Value(456),
				ProjectID:            types.Int64Value(123),
				CredentialsID:        types.Int64Value(22),
				Name:                 types.StringValue("prod"),
				DbtVersion:           types.StringValue("v2-stable"),
				Type:                 types.StringValue("deployment"),
				UseCustomBranch:      types.BoolValue(true),
				CustomBranch:         types.StringValue("main"),
				DeploymentType:       types.StringValue("production"),
				ExtendedAttributesID: types.Int64Value(33),
				// Neither data source fills in connection_id.
				ConnectionID:            types.Int64Null(),
				EnableModelQueryHistory: types.BoolValue(true),
				EnableDbtState:          types.BoolValue(true),
				PrimaryProfileID:        types.Int64Value(55),
			})
			assertSameModel(t, byID[457], EnvironmentDataSourceModel{
				EnvironmentID:           types.Int64Value(457),
				ProjectID:               types.Int64Value(123),
				CredentialsID:           types.Int64Null(),
				Name:                    types.StringValue("test-env"),
				DbtVersion:              types.StringValue("latest"),
				Type:                    types.StringValue("development"),
				UseCustomBranch:         types.BoolValue(false),
				CustomBranch:            types.StringNull(),
				DeploymentType:          types.StringNull(),
				ExtendedAttributesID:    types.Int64Null(),
				ConnectionID:            types.Int64Null(),
				EnableModelQueryHistory: types.BoolValue(false),
				EnableDbtState:          types.BoolNull(),
				PrimaryProfileID:        types.Int64Null(),
			})
		})
	}
}
