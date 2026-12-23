package environment

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	environmentPath = "/v3/accounts/1/projects/123/environments/456/"
	bindingsPath    = environmentPath + "profile-bindings/"
)

func defaultBinding(profileID int) dbt_cloud.ProfileBinding {
	return dbt_cloud.ProfileBinding{ConnectionProfileID: profileID, Tag: dbt_cloud.ProfileBindingTagDefault}
}

func additionalBinding(profileID int) dbt_cloud.ProfileBinding {
	return dbt_cloud.ProfileBinding{ConnectionProfileID: profileID}
}

func connectionProfilesOf(t *testing.T, bindings ...dbt_cloud.ProfileBinding) types.Set {
	t.Helper()
	set, diags := bindingsToSet(bindings)
	if diags.HasError() {
		t.Fatalf("failed to build connection_profiles: %v", diags)
	}
	return set
}

// apiBindings is the body of the profile bindings endpoint.
func apiBindings(warnings []map[string]any, bindings ...dbt_cloud.ProfileBinding) map[string]any {
	items := []any{}
	for _, binding := range bindings {
		var tag any
		if binding.Tag != "" {
			tag = binding.Tag
		}
		items = append(items, map[string]any{"connection_profile_id": binding.ConnectionProfileID, "tag": tag})
	}
	if warnings == nil {
		warnings = []map[string]any{}
	}
	return map[string]any{"connection_profile_bindings": items, "warnings": warnings}
}

// sentBindings is the body the provider sends to the profile bindings endpoint.
func sentBindings(bindings ...map[string]any) map[string]any {
	items := []any{}
	for _, binding := range bindings {
		items = append(items, binding)
	}
	return map[string]any{"connection_profile_bindings": items}
}

func isBindingsCall(call apiCall) bool {
	return strings.HasSuffix(call.Path, "/profile-bindings/")
}

func callSequence(calls []apiCall) []string {
	sequence := []string{}
	for _, call := range calls {
		sequence = append(sequence, call.Method+" "+call.Path)
	}
	return sequence
}

func assertCallSequence(t *testing.T, calls []apiCall, want ...string) {
	t.Helper()
	if got := callSequence(calls); !reflect.DeepEqual(got, want) {
		t.Fatalf("API calls = %v, want %v", got, want)
	}
}

func warningDetails(diags diag.Diagnostics) []string {
	details := []string{}
	for _, warning := range diags.Warnings() {
		details = append(details, warning.Detail())
	}
	return details
}

func TestBindingsFromSet(t *testing.T) {
	ctx := context.Background()

	t.Run("null and unknown sets have no bindings", func(t *testing.T) {
		for _, set := range []types.Set{nullConnectionProfiles(), types.SetUnknown(connectionProfileObjectType)} {
			bindings, diags := bindingsFromSet(ctx, set)
			if diags.HasError() || bindings != nil {
				t.Errorf("bindings=%v diags=%v, want nil and no error", bindings, diags)
			}
		}
	})

	t.Run("an empty set is not the same as no set", func(t *testing.T) {
		bindings, diags := bindingsFromSet(ctx, connectionProfilesOf(t))
		if diags.HasError() || bindings == nil || len(bindings) != 0 {
			t.Errorf("bindings=%#v diags=%v, want an empty list", bindings, diags)
		}
	})

	t.Run("the default binding is sent first, whatever the order of the set", func(t *testing.T) {
		for _, set := range []types.Set{
			connectionProfilesOf(t, defaultBinding(56), additionalBinding(55)),
			connectionProfilesOf(t, additionalBinding(55), defaultBinding(56)),
		} {
			bindings, diags := bindingsFromSet(ctx, set)
			if diags.HasError() {
				t.Fatalf("unexpected error: %v", diags)
			}
			want := []dbt_cloud.ProfileBinding{defaultBinding(56), additionalBinding(55)}
			if !reflect.DeepEqual(bindings, want) {
				t.Errorf("bindings = %+v, want %+v", bindings, want)
			}
		}
	})

	t.Run("the order the API returns does not change the set", func(t *testing.T) {
		forward := connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
		backward := connectionProfilesOf(t, additionalBinding(56), defaultBinding(55))
		if !forward.Equal(backward) {
			t.Errorf("%s != %s", forward, backward)
		}
	})

	t.Run("a binding without a tag is stored with a null tag", func(t *testing.T) {
		var models []ConnectionProfileModel
		set := connectionProfilesOf(t, additionalBinding(56))
		if diags := set.ElementsAs(ctx, &models, false); diags.HasError() {
			t.Fatalf("unexpected error: %v", diags)
		}
		if len(models) != 1 || !models[0].Tag.IsNull() || models[0].ProfileID.ValueInt64() != 56 {
			t.Errorf("stored %+v", models)
		}
	})

	if got := defaultProfileID([]dbt_cloud.ProfileBinding{additionalBinding(56), defaultBinding(55)}); got != 55 {
		t.Errorf("defaultProfileID = %d, want 55", got)
	}
	if got := defaultProfileID([]dbt_cloud.ProfileBinding{additionalBinding(56)}); got != 0 {
		t.Errorf("defaultProfileID without a default = %d, want 0", got)
	}
}

func TestProfileRunWarningDiagnostics(t *testing.T) {
	diags := profileRunWarningDiagnostics([]dbt_cloud.ProfileRunWarning{
		{Reason: "missing_credentials", ConnectionProfileID: 56},
		{Reason: "unsupported_dbt_version", ConnectionProfileID: 56},
		{Reason: "duplicate_adapter_type", ConnectionProfileID: 55},
		{Reason: "unsupported_additional_adapter", ConnectionProfileID: 56},
		{Reason: "a_reason_added_later", ConnectionProfileID: 57},
	})

	if diags.HasError() {
		t.Fatalf("warnings of the API must not be errors: %v", diags)
	}
	details := warningDetails(diags)
	wantFragments := []string{
		"Connection profile 56 is bound to the environment but cannot run: it has no active credentials (missing_credentials).",
		"Connection profile 56 is bound to the environment but cannot run: the dbt version of this environment does not support additional connection profiles (unsupported_dbt_version).",
		"Connection profile 55 is bound to the environment but cannot run: it uses the same adapter type as another connection profile bound to this environment (duplicate_adapter_type).",
		"Connection profile 56 is bound to the environment but cannot run: its adapter type is not supported for an additional connection profile (unsupported_additional_adapter).",
		"Connection profile 57 is bound to the environment but cannot run: a_reason_added_later (a_reason_added_later).",
	}
	if !reflect.DeepEqual(details, wantFragments) {
		t.Errorf("warnings = %q, want %q", details, wantFragments)
	}

	if got := profileRunWarningDiagnostics(nil); len(got) != 0 {
		t.Errorf("no warnings gave %v", got)
	}
}

// An account without multi-adapter support answers 404 on the bindings endpoint. A
// configuration that does not use connection_profiles must never call it.
func TestNoConnectionProfiles_BindingsEndpointIsNeverCalled(t *testing.T) {
	client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
		if isBindingsCall(call) {
			return 404, map[string]any{"status": map[string]any{"code": 404, "user_message": "Not found"}}
		}
		return 200, okEnvelope(apiEnvironment(map[string]any{"primary_profile_id": 99}))
	})
	r, schemaResp := resourceUnderTest(t, client)
	ctx := context.Background()

	createResp := &resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: planOf(t, schemaResp, plannedCreateModel(func(m *EnvironmentResourceModel) {
		m.PrimaryProfileID = types.Int64Value(99)
	}))}, createResp)

	state := stateOf(t, schemaResp, storedModel(func(m *EnvironmentResourceModel) { m.PrimaryProfileID = types.Int64Value(99) }))
	readResp := &resource.ReadResponse{State: state}
	r.Read(ctx, resource.ReadRequest{State: state}, readResp)

	updateResp := &resource.UpdateResponse{State: state}
	r.Update(ctx, resource.UpdateRequest{State: state, Plan: planOf(t, schemaResp, storedModel(func(m *EnvironmentResourceModel) {
		m.Name = types.StringValue("renamed")
	}))}, updateResp)

	deleteResp := &resource.DeleteResponse{State: state}
	r.Delete(ctx, resource.DeleteRequest{State: state}, deleteResp)

	for name, diags := range map[string]diag.Diagnostics{
		"Create": createResp.Diagnostics, "Read": readResp.Diagnostics,
		"Update": updateResp.Diagnostics, "Delete": deleteResp.Diagnostics,
	} {
		if diags.HasError() {
			t.Errorf("%s failed: %v", name, diags)
		}
	}
	for _, call := range *calls {
		if isBindingsCall(call) {
			t.Errorf("called %s %s without connection_profiles", call.Method, call.Path)
		}
	}
	for name, got := range map[string]types.Set{
		"Create": modelIn(t, createResp.State).ConnectionProfiles,
		"Read":   modelIn(t, readResp.State).ConnectionProfiles,
		"Update": modelIn(t, updateResp.State).ConnectionProfiles,
	} {
		if !got.IsNull() {
			t.Errorf("connection_profiles after %s = %s, want null", name, got)
		}
	}
}

func TestCreate_WithConnectionProfiles(t *testing.T) {
	client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
		if isBindingsCall(call) {
			return 200, okEnvelope(apiBindings(
				[]map[string]any{{"reason": "missing_credentials", "connection_profile_id": 56}},
				defaultBinding(55), additionalBinding(56),
			))
		}
		return 201, okEnvelope(apiEnvironment(map[string]any{
			"credentials_id":         22,
			"connection_id":          11,
			"extended_attributes_id": 33,
			"primary_profile_id":     55,
		}))
	})
	r, schemaResp := resourceUnderTest(t, client)

	plan := plannedCreateModel(func(m *EnvironmentResourceModel) {
		m.ConnectionProfiles = connectionProfilesOf(t, additionalBinding(56), defaultBinding(55))
	})
	resp := &resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Create(context.Background(), resource.CreateRequest{Plan: planOf(t, schemaResp, plan)}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create failed: %v", resp.Diagnostics)
	}

	assertCallSequence(t, *calls,
		"POST /v3/accounts/1/projects/123/environments/",
		"PUT "+bindingsPath,
	)
	// The environment is created with the default profile as its primary profile, and
	// without the ids that the profile decides.
	assertBody(t, (*calls)[0].Body, createBody(map[string]any{"primary_profile_id": float64(55)}))
	wantBindings := sentBindings(
		map[string]any{"connection_profile_id": float64(55), "tag": "default"},
		map[string]any{"connection_profile_id": float64(56)},
	)
	if got := (*calls)[1].Body; !reflect.DeepEqual(got, wantBindings) {
		t.Errorf("bindings sent = %v, want %v", got, wantBindings)
	}

	assertSameModel(t, modelIn(t, resp.State), storedModel(func(m *EnvironmentResourceModel) {
		m.CredentialID = types.Int64Value(22)
		m.ConnectionID = types.Int64Value(11)
		m.ExtendedAttributesID = types.Int64Value(33)
		// primary_profile_id is not in the configuration, so it stays out of the state
		m.PrimaryProfileID = types.Int64Null()
		m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
	}))

	if got := warningDetails(resp.Diagnostics); len(got) != 1 || !strings.Contains(got[0], "Connection profile 56") {
		t.Errorf("warnings = %q, want one about connection profile 56", got)
	}
}

func TestCreate_BindingFailureKeepsTheEnvironmentInState(t *testing.T) {
	testCases := []struct {
		name       string
		status     int
		response   map[string]any
		wantDetail string
	}{
		{
			name:   "the API rejects the bindings",
			status: 400,
			response: map[string]any{
				"status": map[string]any{"code": 400, "user_message": "Connection profiles not found: 56"},
			},
			wantDetail: "Connection profiles not found: 56",
		},
		{
			name:       "multi-adapter support is not enabled",
			status:     404,
			response:   map[string]any{"status": map[string]any{"code": 404, "user_message": "Not found"}},
			wantDetail: "multi-adapter support",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
				if isBindingsCall(call) {
					return tc.status, tc.response
				}
				return 201, okEnvelope(apiEnvironment(map[string]any{"connection_id": 11, "primary_profile_id": 55}))
			})
			r, schemaResp := resourceUnderTest(t, client)

			plan := plannedCreateModel(func(m *EnvironmentResourceModel) {
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
			})
			resp := &resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
			r.Create(context.Background(), resource.CreateRequest{Plan: planOf(t, schemaResp, plan)}, resp)

			errs := resp.Diagnostics.Errors()
			if len(errs) != 1 {
				t.Fatalf("got %d errors, want 1: %v", len(errs), resp.Diagnostics)
			}
			if !strings.Contains(errs[0].Detail(), tc.wantDetail) || !strings.Contains(errs[0].Detail(), "Environment 456 of project 123") {
				t.Errorf("error detail = %q, want it to name the environment and contain %q", errs[0].Detail(), tc.wantDetail)
			}
			assertCallSequence(t, *calls, "POST /v3/accounts/1/projects/123/environments/", "PUT "+bindingsPath)

			// The environment exists, so Terraform must know about it.
			assertSameModel(t, modelIn(t, resp.State), storedModel(func(m *EnvironmentResourceModel) {
				m.ConnectionID = types.Int64Value(11)
			}))
		})
	}
}

func TestUpdate_ConnectionProfiles(t *testing.T) {
	profile55 := map[string]any{"credentials_id": 22, "connection_id": 11, "primary_profile_id": 55}
	profile56 := map[string]any{"credentials_id": 24, "connection_id": 13, "primary_profile_id": 56}
	profile57 := map[string]any{"credentials_id": 25, "connection_id": 14, "primary_profile_id": 57}

	// The state of an environment whose primary profile is 55.
	onProfile55 := func(changes ...func(*EnvironmentResourceModel)) EnvironmentResourceModel {
		return storedModel(append([]func(*EnvironmentResourceModel){func(m *EnvironmentResourceModel) {
			m.CredentialID = types.Int64Value(22)
			m.ConnectionID = types.Int64Value(11)
		}}, changes...)...)
	}
	idsUnknown := func(m *EnvironmentResourceModel) {
		m.CredentialID = types.Int64Unknown()
		m.ConnectionID = types.Int64Unknown()
		m.ExtendedAttributesID = types.Int64Unknown()
	}

	testCases := []struct {
		name  string
		state EnvironmentResourceModel
		plan  EnvironmentResourceModel
		// what the API answers, in order: the environment before the update, after it,
		// and after the bindings changed
		before, updated, refreshed map[string]any
		bound                      []dbt_cloud.ProfileBinding
		wantCalls                  []string
		wantUpdateBodyProfile      any // primary_profile_id in the environment update, nil when not sent
		wantBindings               map[string]any
		wantState                  EnvironmentResourceModel
	}{
		{
			name: "an additional profile is added",
			state: onProfile55(func(m *EnvironmentResourceModel) {
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55))
			}),
			plan: onProfile55(func(m *EnvironmentResourceModel) {
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
			}),
			before: profile55, updated: profile55, refreshed: profile55,
			bound:                 []dbt_cloud.ProfileBinding{defaultBinding(55), additionalBinding(56)},
			wantCalls:             []string{"GET " + environmentPath, "POST " + environmentPath, "PUT " + bindingsPath, "GET " + environmentPath},
			wantUpdateBodyProfile: float64(55),
			wantBindings: sentBindings(
				map[string]any{"connection_profile_id": float64(55), "tag": "default"},
				map[string]any{"connection_profile_id": float64(56)},
			),
			wantState: onProfile55(func(m *EnvironmentResourceModel) {
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
			}),
		},
		{
			name: "the default profile is switched: the ids follow the new profile",
			state: onProfile55(func(m *EnvironmentResourceModel) {
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
			}),
			plan: onProfile55(idsUnknown, func(m *EnvironmentResourceModel) {
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(56), additionalBinding(55))
			}),
			before: profile55, updated: profile55, refreshed: profile56,
			bound:                 []dbt_cloud.ProfileBinding{defaultBinding(56), additionalBinding(55)},
			wantCalls:             []string{"GET " + environmentPath, "POST " + environmentPath, "PUT " + bindingsPath, "GET " + environmentPath},
			wantUpdateBodyProfile: float64(55),
			wantBindings: sentBindings(
				map[string]any{"connection_profile_id": float64(56), "tag": "default"},
				map[string]any{"connection_profile_id": float64(55)},
			),
			wantState: storedModel(func(m *EnvironmentResourceModel) {
				m.CredentialID = types.Int64Value(24)
				m.ConnectionID = types.Int64Value(13)
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(56), additionalBinding(55))
			}),
		},
		{
			name: "connection_profiles is removed: the additional profile is unbound, the primary one kept",
			state: onProfile55(func(m *EnvironmentResourceModel) {
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
			}),
			plan:   onProfile55(),
			before: profile55, updated: profile55, refreshed: profile55,
			bound:                 []dbt_cloud.ProfileBinding{defaultBinding(55)},
			wantCalls:             []string{"GET " + environmentPath, "POST " + environmentPath, "PUT " + bindingsPath, "GET " + environmentPath},
			wantUpdateBodyProfile: float64(55),
			wantBindings:          sentBindings(map[string]any{"connection_profile_id": float64(55), "tag": "default"}),
			wantState:             onProfile55(),
		},
		{
			name: "primary_profile_id is replaced by connection_profiles",
			state: onProfile55(func(m *EnvironmentResourceModel) {
				m.PrimaryProfileID = types.Int64Value(55)
			}),
			plan: onProfile55(func(m *EnvironmentResourceModel) {
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
			}),
			before: profile55, updated: profile55, refreshed: profile55,
			bound:     []dbt_cloud.ProfileBinding{defaultBinding(55), additionalBinding(56)},
			wantCalls: []string{"GET " + environmentPath, "POST " + environmentPath, "PUT " + bindingsPath, "GET " + environmentPath},
			// the environment keeps its primary profile: saved without one, dbt Cloud would
			// make it a new profile
			wantUpdateBodyProfile: float64(55),
			wantBindings: sentBindings(
				map[string]any{"connection_profile_id": float64(55), "tag": "default"},
				map[string]any{"connection_profile_id": float64(56)},
			),
			wantState: onProfile55(func(m *EnvironmentResourceModel) {
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
			}),
		},
		{
			name: "connection_profiles is replaced by another primary_profile_id: the new primary profile is not switched back",
			state: onProfile55(func(m *EnvironmentResourceModel) {
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
			}),
			plan: onProfile55(idsUnknown, func(m *EnvironmentResourceModel) {
				m.PrimaryProfileID = types.Int64Value(57)
			}),
			before: profile55, updated: profile57, refreshed: profile57,
			bound:                 []dbt_cloud.ProfileBinding{defaultBinding(57)},
			wantCalls:             []string{"GET " + environmentPath, "POST " + environmentPath, "PUT " + bindingsPath, "GET " + environmentPath},
			wantUpdateBodyProfile: float64(57),
			wantBindings:          sentBindings(map[string]any{"connection_profile_id": float64(57), "tag": "default"}),
			wantState: storedModel(func(m *EnvironmentResourceModel) {
				m.CredentialID = types.Int64Value(25)
				m.ConnectionID = types.Int64Value(14)
				m.PrimaryProfileID = types.Int64Value(57)
			}),
		},
		{
			name: "unchanged connection_profiles are not sent again",
			state: onProfile55(func(m *EnvironmentResourceModel) {
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
			}),
			plan: onProfile55(func(m *EnvironmentResourceModel) {
				m.Name = types.StringValue("renamed")
				m.ConnectionProfiles = connectionProfilesOf(t, additionalBinding(56), defaultBinding(55))
			}),
			before: profile55, updated: profile55,
			wantCalls:             []string{"GET " + environmentPath, "POST " + environmentPath},
			wantUpdateBodyProfile: float64(55),
			wantState: onProfile55(func(m *EnvironmentResourceModel) {
				m.Name = types.StringValue("renamed")
				m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
			}),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			environmentReads := 0
			client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
				switch {
				case isBindingsCall(call):
					return 200, okEnvelope(apiBindings(nil, tc.bound...))
				case call.Method == http.MethodPost:
					return 200, okEnvelope(apiEnvironment(tc.updated))
				default:
					environmentReads++
					if environmentReads == 1 {
						return 200, okEnvelope(apiEnvironment(tc.before))
					}
					return 200, okEnvelope(apiEnvironment(tc.refreshed))
				}
			})
			r, schemaResp := resourceUnderTest(t, client)

			state := stateOf(t, schemaResp, tc.state)
			resp := &resource.UpdateResponse{State: state}
			r.Update(context.Background(), resource.UpdateRequest{State: state, Plan: planOf(t, schemaResp, tc.plan)}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("Update failed: %v", resp.Diagnostics)
			}

			assertCallSequence(t, *calls, tc.wantCalls...)
			if got := (*calls)[1].Body["primary_profile_id"]; !reflect.DeepEqual(got, tc.wantUpdateBodyProfile) {
				t.Errorf("primary_profile_id in the environment update = %v, want %v", got, tc.wantUpdateBodyProfile)
			}
			if tc.wantBindings != nil {
				if got := (*calls)[2].Body; !reflect.DeepEqual(got, tc.wantBindings) {
					t.Errorf("bindings sent = %v, want %v", got, tc.wantBindings)
				}
			}
			assertSameModel(t, modelIn(t, resp.State), tc.wantState)
		})
	}
}

func TestUpdate_BindingFailureKeepsTheUpdatedEnvironmentAndTheOldBindings(t *testing.T) {
	client, _ := newFakeAPI(t, func(call apiCall) (int, any) {
		if isBindingsCall(call) {
			return 400, map[string]any{"status": map[string]any{"code": 400, "user_message": "Connection profiles not found: 57"}}
		}
		if call.Method == http.MethodPost {
			return 200, okEnvelope(apiEnvironment(map[string]any{"name": "renamed", "connection_id": 11, "primary_profile_id": 55}))
		}
		return 200, okEnvelope(apiEnvironment(map[string]any{"connection_id": 11, "primary_profile_id": 55}))
	})
	r, schemaResp := resourceUnderTest(t, client)

	oldBindings := connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
	state := stateOf(t, schemaResp, storedModel(func(m *EnvironmentResourceModel) {
		m.ConnectionID = types.Int64Value(11)
		m.ConnectionProfiles = oldBindings
	}))
	plan := planOf(t, schemaResp, storedModel(func(m *EnvironmentResourceModel) {
		m.Name = types.StringValue("renamed")
		m.ConnectionID = types.Int64Value(11)
		m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(57))
	}))
	resp := &resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{State: state, Plan: plan}, resp)

	errs := resp.Diagnostics.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Detail(), "Connection profiles not found: 57") {
		t.Fatalf("errors = %v, want the one of the API", resp.Diagnostics)
	}
	assertSameModel(t, modelIn(t, resp.State), storedModel(func(m *EnvironmentResourceModel) {
		m.Name = types.StringValue("renamed")
		m.ConnectionID = types.Int64Value(11)
		m.ConnectionProfiles = oldBindings
	}))
}

func TestUpdate_WarningsOfTheAPIAreWarnings(t *testing.T) {
	client, _ := newFakeAPI(t, func(call apiCall) (int, any) {
		if isBindingsCall(call) {
			return 200, okEnvelope(apiBindings(
				[]map[string]any{{"reason": "unsupported_dbt_version", "connection_profile_id": 56}},
				defaultBinding(55), additionalBinding(56),
			))
		}
		return 200, okEnvelope(apiEnvironment(map[string]any{"primary_profile_id": 55}))
	})
	r, schemaResp := resourceUnderTest(t, client)

	state := stateOf(t, schemaResp, storedModel(func(m *EnvironmentResourceModel) {
		m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55))
	}))
	plan := planOf(t, schemaResp, storedModel(func(m *EnvironmentResourceModel) {
		m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
	}))
	resp := &resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{State: state, Plan: plan}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("Update failed on a warning: %v", resp.Diagnostics)
	}
	if got := warningDetails(resp.Diagnostics); len(got) != 1 || !strings.Contains(got[0], "unsupported_dbt_version") {
		t.Errorf("warnings = %q, want the one of the API", got)
	}
}

func TestRead_ConnectionProfiles(t *testing.T) {
	testCases := []struct {
		name  string
		state types.Set
		bound []dbt_cloud.ProfileBinding
		want  types.Set
	}{
		{
			name:  "the order of the API does not matter",
			state: connectionProfilesOf(t, defaultBinding(55), additionalBinding(56)),
			bound: []dbt_cloud.ProfileBinding{additionalBinding(56), defaultBinding(55)},
			want:  connectionProfilesOf(t, defaultBinding(55), additionalBinding(56)),
		},
		{
			name:  "a profile bound outside of Terraform shows up",
			state: connectionProfilesOf(t, defaultBinding(55)),
			bound: []dbt_cloud.ProfileBinding{defaultBinding(55), additionalBinding(56)},
			want:  connectionProfilesOf(t, defaultBinding(55), additionalBinding(56)),
		},
		{
			name:  "a default profile switched outside of Terraform shows up",
			state: connectionProfilesOf(t, defaultBinding(55), additionalBinding(56)),
			bound: []dbt_cloud.ProfileBinding{defaultBinding(56)},
			want:  connectionProfilesOf(t, defaultBinding(56)),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
				if isBindingsCall(call) {
					// warnings are not reported on read
					return 200, okEnvelope(apiBindings(
						[]map[string]any{{"reason": "missing_credentials", "connection_profile_id": 56}},
						tc.bound...,
					))
				}
				return 200, okEnvelope(apiEnvironment(map[string]any{"primary_profile_id": 55}))
			})
			r, schemaResp := resourceUnderTest(t, client)

			state := stateOf(t, schemaResp, storedModel(func(m *EnvironmentResourceModel) { m.ConnectionProfiles = tc.state }))
			resp := &resource.ReadResponse{State: state}
			r.Read(context.Background(), resource.ReadRequest{State: state}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("Read failed: %v", resp.Diagnostics)
			}

			assertCallSequence(t, *calls, "GET "+environmentPath, "GET "+bindingsPath)
			got := modelIn(t, resp.State)
			if !got.ConnectionProfiles.Equal(tc.want) {
				t.Errorf("connection_profiles = %s, want %s", got.ConnectionProfiles, tc.want)
			}
			if !got.PrimaryProfileID.IsNull() {
				t.Errorf("primary_profile_id = %s, want null", got.PrimaryProfileID)
			}
			if len(resp.Diagnostics) != 0 {
				t.Errorf("Read reported %v, want nothing", resp.Diagnostics)
			}
		})
	}
}

// Multi-adapter support was turned off for the account after the profiles were bound.
func TestRead_BindingsEndpointNotFoundIsIgnored(t *testing.T) {
	client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
		if isBindingsCall(call) {
			return 404, map[string]any{"status": map[string]any{"code": 404, "user_message": "Not found"}}
		}
		return 200, okEnvelope(apiEnvironment(map[string]any{"name": "renamed"}))
	})
	r, schemaResp := resourceUnderTest(t, client)

	bindings := connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
	state := stateOf(t, schemaResp, storedModel(func(m *EnvironmentResourceModel) { m.ConnectionProfiles = bindings }))
	resp := &resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, resp)

	if len(resp.Diagnostics) != 0 {
		t.Fatalf("Read reported %v, want nothing", resp.Diagnostics)
	}
	assertCallSequence(t, *calls, "GET "+environmentPath, "GET "+bindingsPath)
	// The environment is refreshed, and the bindings that could not be read are kept.
	assertSameModel(t, modelIn(t, resp.State), storedModel(func(m *EnvironmentResourceModel) {
		m.Name = types.StringValue("renamed")
		m.ConnectionProfiles = bindings
	}))
}

func TestRead_BindingsErrorKeepsState(t *testing.T) {
	client, _ := newFakeAPI(t, func(call apiCall) (int, any) {
		if isBindingsCall(call) {
			return 403, map[string]any{"status": map[string]any{"code": 403, "user_message": "Forbidden"}}
		}
		return 200, okEnvelope(apiEnvironment(map[string]any{"name": "renamed"}))
	})
	r, schemaResp := resourceUnderTest(t, client)

	model := storedModel(func(m *EnvironmentResourceModel) {
		m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
	})
	state := stateOf(t, schemaResp, model)
	resp := &resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, resp)

	errs := resp.Diagnostics.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Summary(), "Error getting the connection profiles") {
		t.Fatalf("errors = %v, want the one of the bindings endpoint", resp.Diagnostics)
	}
	// The environment is not removed from the state: only its bindings could not be read.
	assertSameModel(t, modelIn(t, resp.State), model)
}

// Multi-adapter support was turned off for the account after the profiles were bound:
// connection_profiles can still be removed from the configuration.
func TestUpdate_RemovingConnectionProfilesIgnoresEndpointNotFound(t *testing.T) {
	client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
		if isBindingsCall(call) {
			return 404, map[string]any{"status": map[string]any{"code": 404, "user_message": "Not found"}}
		}
		return 200, okEnvelope(apiEnvironment(map[string]any{"connection_id": 11, "primary_profile_id": 55}))
	})
	r, schemaResp := resourceUnderTest(t, client)

	state := stateOf(t, schemaResp, storedModel(func(m *EnvironmentResourceModel) {
		m.ConnectionID = types.Int64Value(11)
		m.ConnectionProfiles = connectionProfilesOf(t, defaultBinding(55), additionalBinding(56))
	}))
	plan := planOf(t, schemaResp, storedModel(func(m *EnvironmentResourceModel) {
		m.ConnectionID = types.Int64Value(11)
	}))
	resp := &resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{State: state, Plan: plan}, resp)

	if len(resp.Diagnostics) != 0 {
		t.Fatalf("Update reported %v, want nothing", resp.Diagnostics)
	}
	assertCallSequence(t, *calls, "GET "+environmentPath, "POST "+environmentPath, "PUT "+bindingsPath)
	assertSameModel(t, modelIn(t, resp.State), storedModel(func(m *EnvironmentResourceModel) {
		m.ConnectionID = types.Int64Value(11)
	}))
}

func readSingleDataSource(t *testing.T, client *dbt_cloud.Client) (SingleEnvironmentDataSourceModel, diag.Diagnostics) {
	t.Helper()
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

	var got SingleEnvironmentDataSourceModel
	if !resp.Diagnostics.HasError() {
		if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("failed to read state: %v", diags)
		}
	}
	return got, resp.Diagnostics
}

func TestDataSourceRead_ConnectionProfiles(t *testing.T) {
	t.Run("deployment environment", func(t *testing.T) {
		client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
			if isBindingsCall(call) {
				return 200, okEnvelope(apiBindings(nil, defaultBinding(55), additionalBinding(56)))
			}
			return 200, okEnvelope(apiEnvironment(map[string]any{"primary_profile_id": 55}))
		})

		got, diags := readSingleDataSource(t, client)
		if diags.HasError() {
			t.Fatalf("Read failed: %v", diags)
		}
		assertCallSequence(t, *calls, "GET "+environmentPath, "GET "+bindingsPath)
		if want := connectionProfilesOf(t, defaultBinding(55), additionalBinding(56)); !got.ConnectionProfiles.Equal(want) {
			t.Errorf("connection_profiles = %s, want %s", got.ConnectionProfiles, want)
		}
		if got.PrimaryProfileID.ValueInt64() != 55 {
			t.Errorf("primary_profile_id = %s, want 55", got.PrimaryProfileID)
		}
	})

	t.Run("development environment: the bindings endpoint is not called", func(t *testing.T) {
		client, calls := newFakeAPI(t, func(call apiCall) (int, any) {
			return 200, okEnvelope(apiEnvironment(map[string]any{"type": "development"}))
		})

		got, diags := readSingleDataSource(t, client)
		if diags.HasError() {
			t.Fatalf("Read failed: %v", diags)
		}
		assertCallSequence(t, *calls, "GET "+environmentPath)
		if !got.ConnectionProfiles.IsNull() {
			t.Errorf("connection_profiles = %s, want null", got.ConnectionProfiles)
		}
	})

	// 404 is what the endpoint answers when multi-adapter support is not enabled.
	for _, status := range []int{404, 403, 500} {
		t.Run(fmt.Sprintf("bindings cannot be read (%d): null, not an error", status), func(t *testing.T) {
			client, _ := newFakeAPI(t, func(call apiCall) (int, any) {
				if isBindingsCall(call) {
					return status, map[string]any{"status": map[string]any{"code": status, "user_message": "Not found"}}
				}
				return 200, okEnvelope(apiEnvironment(nil))
			})

			got, diags := readSingleDataSource(t, client)
			if len(diags) != 0 {
				t.Fatalf("Read reported %v, want nothing", diags)
			}
			if !got.ConnectionProfiles.IsNull() {
				t.Errorf("connection_profiles = %s, want null", got.ConnectionProfiles)
			}
		})
	}
}

func TestSchemas_AreValid(t *testing.T) {
	ctx := context.Background()

	var resourceSchema resource.SchemaResponse
	(&environmentResource{}).Schema(ctx, resource.SchemaRequest{}, &resourceSchema)
	if diags := resourceSchema.Schema.ValidateImplementation(ctx); diags.HasError() {
		t.Errorf("resource schema: %v", diags)
	}

	var single datasource.SchemaResponse
	(&environmentDataSource{}).Schema(ctx, datasource.SchemaRequest{}, &single)
	if diags := single.Schema.ValidateImplementation(ctx); diags.HasError() {
		t.Errorf("dbtcloud_environment data source schema: %v", diags)
	}

	var all datasource.SchemaResponse
	(&environmentsDataSources{}).Schema(ctx, datasource.SchemaRequest{}, &all)
	if diags := all.Schema.ValidateImplementation(ctx); diags.HasError() {
		t.Errorf("dbtcloud_environments data source schema: %v", diags)
	}
	// Only the single data source reads the bindings: one more request per environment
	// is too much for the list.
	if _, has := single.Schema.Attributes["connection_profiles"]; !has {
		t.Errorf("dbtcloud_environment data source has no connection_profiles")
	}
}
