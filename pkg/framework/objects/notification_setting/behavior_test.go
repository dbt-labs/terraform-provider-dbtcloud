package notification_setting

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestDelete_404IsTreatedAsSuccess is a regression test for #718: Delete used
// to surface any API error as a hard failure, including a 404 returned when
// the notification setting was already gone server-side, which failed
// terraform apply even though the resource had, in effect, been deleted.
func TestDelete_404IsTreatedAsSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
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

	r := &notificationSettingResource{client: client}

	var schemaResp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("unexpected schema error: %v", schemaResp.Diagnostics)
	}

	model := &NotificationSettingResourceModel{
		ID:          types.Int64Value(42),
		Name:        types.StringValue("test-setting"),
		Description: types.StringNull(),
		Channels:    []NotificationSettingChannelModel{},
		Rules:       []NotificationSettingRuleModel{},
	}

	state := tfsdk.State{Schema: schemaResp.Schema}
	if diags := state.Set(context.Background(), model); diags.HasError() {
		t.Fatalf("failed to build state fixture: %v", diags)
	}

	resp := &resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("regression: Delete failed on a 404 instead of treating it as an idempotent success: %v", resp.Diagnostics)
	}
}

func newTestResource(t *testing.T, handler http.HandlerFunc) (*notificationSettingResource, resource.SchemaResponse) {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("failed to parse test server URL: %v", err)
	}

	r := &notificationSettingResource{
		client: &dbt_cloud.Client{
			HostURL:    u,
			HTTPClient: server.Client(),
			AccountID:  1,
			MaxRetries: 1,
		},
	}

	var schemaResp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("unexpected schema error: %v", schemaResp.Diagnostics)
	}

	return r, schemaResp
}

func int64Ptr(v int64) *int64    { return &v }
func stringPtr(v string) *string { return &v }

func TestCreateAndUpdate_PreservePlannedOrderWhenAPIReturnsReorderedItems(t *testing.T) {
	// Given a setting with 2 Teams channels and 6 rules (scoped jobs plus an all-jobs rule)
	// where the API returns the same channels and rules in a different order
	apiPayload := dbt_cloud.NotificationSetting{
		ID:          int64Ptr(99),
		AccountID:   1,
		Name:        "teams-alerts",
		Description: stringPtr(""),
		IsActive:    true,
		Channels: []dbt_cloud.NotificationSettingChannel{
			{
				ID:             int64Ptr(202),
				ChannelType:    "teams",
				TeamsTeamID:    stringPtr("team-b"),
				TeamsChannelID: stringPtr("chan-b"),
			},
			{
				ID:             int64Ptr(201),
				ChannelType:    "teams",
				TeamsTeamID:    stringPtr("team-a"),
				TeamsChannelID: stringPtr("chan-a"),
			},
		},
		Rules: []dbt_cloud.NotificationSettingRule{
			{ID: int64Ptr(101), JobID: int64Ptr(10), JobName: stringPtr("Job 10"), TriggerOn: "run_errored"},
			{ID: int64Ptr(103), JobID: int64Ptr(20), JobName: stringPtr("Job 20"), TriggerOn: "run_errored"},
			{ID: int64Ptr(106), JobID: nil, JobName: nil, TriggerOn: "run_cancelled"},
			{ID: int64Ptr(105), JobID: int64Ptr(30), JobName: stringPtr("Job 30"), TriggerOn: "run_warning"},
			{ID: int64Ptr(102), JobID: int64Ptr(10), JobName: stringPtr("Job 10"), TriggerOn: "run_warning"},
			{ID: int64Ptr(104), JobID: int64Ptr(20), JobName: stringPtr("Job 20"), TriggerOn: "run_warning"},
		},
	}

	r, schemaResp := newTestResource(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		} else {
			w.WriteHeader(http.StatusOK)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": map[string]any{"code": 200, "is_success": true},
			"data":   apiPayload,
		})
	})

	plannedModel := func(id types.Int64) NotificationSettingResourceModel {
		return NotificationSettingResourceModel{
			ID:          id,
			Name:        types.StringValue("teams-alerts"),
			Description: types.StringNull(),
			Channels: []NotificationSettingChannelModel{
				{ID: types.Int64Unknown(), ChannelType: types.StringValue("teams"), TeamsTeamID: types.StringValue("team-a"), TeamsChannelID: types.StringValue("chan-a")},
				{ID: types.Int64Unknown(), ChannelType: types.StringValue("teams"), TeamsTeamID: types.StringValue("team-b"), TeamsChannelID: types.StringValue("chan-b")},
			},
			Rules: []NotificationSettingRuleModel{
				{ID: types.Int64Unknown(), JobID: types.Int64Value(10), JobName: types.StringUnknown(), TriggerOn: types.StringValue("run_errored")},
				{ID: types.Int64Unknown(), JobID: types.Int64Value(10), JobName: types.StringUnknown(), TriggerOn: types.StringValue("run_warning")},
				{ID: types.Int64Unknown(), JobID: types.Int64Value(20), JobName: types.StringUnknown(), TriggerOn: types.StringValue("run_errored")},
				{ID: types.Int64Unknown(), JobID: types.Int64Value(20), JobName: types.StringUnknown(), TriggerOn: types.StringValue("run_warning")},
				{ID: types.Int64Unknown(), JobID: types.Int64Value(30), JobName: types.StringUnknown(), TriggerOn: types.StringValue("run_warning")},
				{ID: types.Int64Unknown(), JobID: types.Int64Null(), JobName: types.StringUnknown(), TriggerOn: types.StringValue("run_cancelled")},
			},
		}
	}

	assertMatchesPlan := func(t *testing.T, op string, got NotificationSettingResourceModel) {
		t.Helper()

		wantChannels := []NotificationSettingChannelModel{
			{ID: types.Int64Value(201), ChannelType: types.StringValue("teams"), TeamsTeamID: types.StringValue("team-a"), TeamsChannelID: types.StringValue("chan-a")},
			{ID: types.Int64Value(202), ChannelType: types.StringValue("teams"), TeamsTeamID: types.StringValue("team-b"), TeamsChannelID: types.StringValue("chan-b")},
		}
		if len(got.Channels) != len(wantChannels) {
			t.Fatalf("%s: got %d channels, want %d", op, len(got.Channels), len(wantChannels))
		}
		for i, want := range wantChannels {
			if got.Channels[i] != want {
				t.Errorf("%s channels[%d]: got %+v, want %+v", op, i, got.Channels[i], want)
			}
		}

		wantRules := []NotificationSettingRuleModel{
			{ID: types.Int64Value(101), JobID: types.Int64Value(10), JobName: types.StringValue("Job 10"), TriggerOn: types.StringValue("run_errored")},
			{ID: types.Int64Value(102), JobID: types.Int64Value(10), JobName: types.StringValue("Job 10"), TriggerOn: types.StringValue("run_warning")},
			{ID: types.Int64Value(103), JobID: types.Int64Value(20), JobName: types.StringValue("Job 20"), TriggerOn: types.StringValue("run_errored")},
			{ID: types.Int64Value(104), JobID: types.Int64Value(20), JobName: types.StringValue("Job 20"), TriggerOn: types.StringValue("run_warning")},
			{ID: types.Int64Value(105), JobID: types.Int64Value(30), JobName: types.StringValue("Job 30"), TriggerOn: types.StringValue("run_warning")},
			{ID: types.Int64Value(106), JobID: types.Int64Null(), JobName: types.StringNull(), TriggerOn: types.StringValue("run_cancelled")},
		}
		if len(got.Rules) != len(wantRules) {
			t.Fatalf("%s: got %d rules, want %d", op, len(got.Rules), len(wantRules))
		}
		for i, want := range wantRules {
			if got.Rules[i] != want {
				t.Errorf("%s rules[%d]: got %+v, want %+v", op, i, got.Rules[i], want)
			}
		}
	}

	// When Create applies the plan
	createPlanModel := plannedModel(types.Int64Unknown())
	createPlan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := createPlan.Set(context.Background(), &createPlanModel); diags.HasError() {
		t.Fatalf("failed to build create plan: %v", diags)
	}
	createResp := &resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Create(context.Background(), resource.CreateRequest{Plan: createPlan}, createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("Create returned unexpected diagnostics: %v", createResp.Diagnostics)
	}

	// Then Create preserves the planned channel and rule order and attaches each item's own ID and job_name
	var createdState NotificationSettingResourceModel
	if diags := createResp.State.Get(context.Background(), &createdState); diags.HasError() {
		t.Fatalf("failed to read created state: %v", diags)
	}
	assertMatchesPlan(t, "Create", createdState)

	// When Update applies the plan against an existing setting ID
	updatePlanModel := plannedModel(types.Int64Value(99))
	updatePlan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := updatePlan.Set(context.Background(), &updatePlanModel); diags.HasError() {
		t.Fatalf("failed to build update plan: %v", diags)
	}
	updateResp := &resource.UpdateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.Update(context.Background(), resource.UpdateRequest{Plan: updatePlan}, updateResp)
	if updateResp.Diagnostics.HasError() {
		t.Fatalf("Update returned unexpected diagnostics: %v", updateResp.Diagnostics)
	}

	// Then Update preserves the planned channel and rule order and attaches each item's own ID and job_name
	var updatedState NotificationSettingResourceModel
	if diags := updateResp.State.Get(context.Background(), &updatedState); diags.HasError() {
		t.Fatalf("failed to read updated state: %v", diags)
	}
	assertMatchesPlan(t, "Update", updatedState)
}

func TestRead_PreservesStateOrderWhenMultisetMatches(t *testing.T) {
	// Given prior state has 2 channels and 3 rules, and GET returns the same multiset
	// in reversed order with an updated job_name
	r, schemaResp := newTestResource(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("unexpected method %s", req.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": map[string]any{"code": 200, "is_success": true},
			"data": dbt_cloud.NotificationSetting{
				ID:          int64Ptr(99),
				AccountID:   1,
				Name:        "teams-alerts",
				Description: stringPtr(""),
				IsActive:    true,
				Channels: []dbt_cloud.NotificationSettingChannel{
					{ID: int64Ptr(202), ChannelType: "teams", TeamsTeamID: stringPtr("team-b"), TeamsChannelID: stringPtr("chan-b")},
					{ID: int64Ptr(201), ChannelType: "teams", TeamsTeamID: stringPtr("team-a"), TeamsChannelID: stringPtr("chan-a")},
				},
				Rules: []dbt_cloud.NotificationSettingRule{
					{ID: int64Ptr(103), JobID: nil, JobName: nil, TriggerOn: "run_cancelled"},
					{ID: int64Ptr(102), JobID: int64Ptr(10), JobName: stringPtr("Renamed Job 10"), TriggerOn: "run_warning"},
					{ID: int64Ptr(101), JobID: int64Ptr(10), JobName: stringPtr("Renamed Job 10"), TriggerOn: "run_errored"},
				},
			},
		})
	})

	prior := NotificationSettingResourceModel{
		ID:          types.Int64Value(99),
		Name:        types.StringValue("teams-alerts"),
		Description: types.StringNull(),
		Channels: []NotificationSettingChannelModel{
			{ID: types.Int64Value(201), ChannelType: types.StringValue("teams"), TeamsTeamID: types.StringValue("team-a"), TeamsChannelID: types.StringValue("chan-a")},
			{ID: types.Int64Value(202), ChannelType: types.StringValue("teams"), TeamsTeamID: types.StringValue("team-b"), TeamsChannelID: types.StringValue("chan-b")},
		},
		Rules: []NotificationSettingRuleModel{
			{ID: types.Int64Value(101), JobID: types.Int64Value(10), JobName: types.StringValue("Old Job 10"), TriggerOn: types.StringValue("run_errored")},
			{ID: types.Int64Value(102), JobID: types.Int64Value(10), JobName: types.StringValue("Old Job 10"), TriggerOn: types.StringValue("run_warning")},
			{ID: types.Int64Value(103), JobID: types.Int64Null(), JobName: types.StringNull(), TriggerOn: types.StringValue("run_cancelled")},
		},
	}

	state := tfsdk.State{Schema: schemaResp.Schema}
	if diags := state.Set(context.Background(), &prior); diags.HasError() {
		t.Fatalf("failed to set prior state: %v", diags)
	}

	// When Read refreshes state
	readResp := &resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("Read returned unexpected diagnostics: %v", readResp.Diagnostics)
	}

	// Then prior channel and rule order is kept while computed fields refresh from the API
	var refreshed NotificationSettingResourceModel
	if diags := readResp.State.Get(context.Background(), &refreshed); diags.HasError() {
		t.Fatalf("failed to get refreshed state: %v", diags)
	}

	if len(refreshed.Channels) != 2 || refreshed.Channels[0].TeamsChannelID.ValueString() != "chan-a" || refreshed.Channels[1].TeamsChannelID.ValueString() != "chan-b" {
		t.Errorf("Read did not preserve channel order: got %+v", refreshed.Channels)
	}

	wantRules := []NotificationSettingRuleModel{
		{ID: types.Int64Value(101), JobID: types.Int64Value(10), JobName: types.StringValue("Renamed Job 10"), TriggerOn: types.StringValue("run_errored")},
		{ID: types.Int64Value(102), JobID: types.Int64Value(10), JobName: types.StringValue("Renamed Job 10"), TriggerOn: types.StringValue("run_warning")},
		{ID: types.Int64Value(103), JobID: types.Int64Null(), JobName: types.StringNull(), TriggerOn: types.StringValue("run_cancelled")},
	}
	if len(refreshed.Rules) != len(wantRules) {
		t.Fatalf("Read rules count: got %d, want %d", len(refreshed.Rules), len(wantRules))
	}
	for i, want := range wantRules {
		if refreshed.Rules[i] != want {
			t.Errorf("Read rules[%d]: got %+v, want %+v", i, refreshed.Rules[i], want)
		}
	}
}

func TestRead_SurfacesAPIDriftAndImportOrder(t *testing.T) {
	apiSetting := dbt_cloud.NotificationSetting{
		ID:          int64Ptr(99),
		AccountID:   1,
		Name:        "teams-alerts",
		Description: stringPtr("from-api"),
		IsActive:    true,
		Channels: []dbt_cloud.NotificationSettingChannel{
			{ID: int64Ptr(201), ChannelType: "teams", TeamsTeamID: stringPtr("team-a"), TeamsChannelID: stringPtr("chan-a")},
			{ID: int64Ptr(202), ChannelType: "teams", TeamsTeamID: stringPtr("team-b"), TeamsChannelID: stringPtr("chan-b")},
			{ID: int64Ptr(203), ChannelType: "teams", TeamsTeamID: stringPtr("team-b"), TeamsChannelID: stringPtr("chan-b")},
		},
		Rules: []dbt_cloud.NotificationSettingRule{
			{ID: int64Ptr(101), JobID: int64Ptr(10), JobName: stringPtr("Job 10"), TriggerOn: "run_errored"},
			{ID: int64Ptr(102), JobID: int64Ptr(999), JobName: stringPtr("Out-of-band Job"), TriggerOn: "run_warning"},
		},
	}

	r, schemaResp := newTestResource(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": map[string]any{"code": 200, "is_success": true},
			"data":   apiSetting,
		})
	})

	t.Run("import with empty prior slices takes API order", func(t *testing.T) {
		// Given state seeded only with ID from ImportState
		imported := NotificationSettingResourceModel{ID: types.Int64Value(99)}
		state := tfsdk.State{Schema: schemaResp.Schema}
		if diags := state.Set(context.Background(), &imported); diags.HasError() {
			t.Fatalf("failed to set imported state: %v", diags)
		}

		// When Read runs after import
		readResp := &resource.ReadResponse{State: state}
		r.Read(context.Background(), resource.ReadRequest{State: state}, readResp)
		if readResp.Diagnostics.HasError() {
			t.Fatalf("Read failed: %v", readResp.Diagnostics)
		}

		// Then state takes the API's channels and rules verbatim
		var got NotificationSettingResourceModel
		if diags := readResp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("failed to get state: %v", diags)
		}
		if len(got.Channels) != 3 || len(got.Rules) != 2 || got.Rules[1].JobID.ValueInt64() != 999 {
			t.Errorf("unexpected imported state: channels=%+v rules=%+v", got.Channels, got.Rules)
		}
	})

	t.Run("out-of-band rule change and differing duplicate channel counts take API order", func(t *testing.T) {
		// Given prior state has [chan-a, chan-a, chan-b] (different duplicate counts than API's [chan-a, chan-b, chan-b])
		// and a different second rule than the API's out-of-band edit
		prior := NotificationSettingResourceModel{
			ID:          types.Int64Value(99),
			Name:        types.StringValue("teams-alerts"),
			Description: types.StringValue("from-api"),
			Channels: []NotificationSettingChannelModel{
				{ID: types.Int64Value(201), ChannelType: types.StringValue("teams"), TeamsTeamID: types.StringValue("team-a"), TeamsChannelID: types.StringValue("chan-a")},
				{ID: types.Int64Value(204), ChannelType: types.StringValue("teams"), TeamsTeamID: types.StringValue("team-a"), TeamsChannelID: types.StringValue("chan-a")},
				{ID: types.Int64Value(202), ChannelType: types.StringValue("teams"), TeamsTeamID: types.StringValue("team-b"), TeamsChannelID: types.StringValue("chan-b")},
			},
			Rules: []NotificationSettingRuleModel{
				{ID: types.Int64Value(102), JobID: types.Int64Value(10), JobName: types.StringValue("Job 10"), TriggerOn: types.StringValue("run_warning")},
				{ID: types.Int64Value(101), JobID: types.Int64Value(10), JobName: types.StringValue("Job 10"), TriggerOn: types.StringValue("run_errored")},
			},
		}
		state := tfsdk.State{Schema: schemaResp.Schema}
		if diags := state.Set(context.Background(), &prior); diags.HasError() {
			t.Fatalf("failed to set prior state: %v", diags)
		}

		// When Read runs against the drifted API response
		readResp := &resource.ReadResponse{State: state}
		r.Read(context.Background(), resource.ReadRequest{State: state}, readResp)
		if readResp.Diagnostics.HasError() {
			t.Fatalf("Read failed: %v", readResp.Diagnostics)
		}

		// Then Read takes the API slices so Terraform plans the real drift
		var got NotificationSettingResourceModel
		if diags := readResp.State.Get(context.Background(), &got); diags.HasError() {
			t.Fatalf("failed to get state: %v", diags)
		}
		if len(got.Channels) != 3 || got.Channels[1].TeamsChannelID.ValueString() != "chan-b" || got.Channels[2].TeamsChannelID.ValueString() != "chan-b" {
			t.Errorf("expected API channels when duplicate counts differ, got %+v", got.Channels)
		}
		if len(got.Rules) != 2 || got.Rules[1].JobID.ValueInt64() != 999 {
			t.Errorf("expected API rules when rule set drifted, got %+v", got.Rules)
		}
	})
}
