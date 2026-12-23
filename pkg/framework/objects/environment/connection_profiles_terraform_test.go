package environment_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/framework/acctest_helper"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The tests in this file run Terraform itself against a fake of the dbt Cloud API that
// follows the rules of the environments and profile bindings endpoints. After every apply
// the test framework plans again and fails when that plan is not empty, so each step also
// checks that the configuration and the state agree: no drift.

const (
	fakeProjectID     = 1
	fakeEnvironmentID = 100
	// the id of the profile the API creates for an environment configured without one
	fakeImplicitProfileID = 900

	envResourceName   = "dbtcloud_environment.test"
	envDataSourceName = "data.dbtcloud_environment.test"
)

var (
	fakeEnvironmentsPath = fmt.Sprintf("/v3/accounts/1/projects/%d/environments/", fakeProjectID)
	fakeEnvironmentPath  = fmt.Sprintf("%s%d/", fakeEnvironmentsPath, fakeEnvironmentID)
	fakeBindingsPath     = fakeEnvironmentPath + "profile-bindings/"
)

type fakeProfile struct {
	ConnectionID  int
	CredentialsID int
	// whether the API warns that the profile cannot run
	MissingCredentials bool
}

// fakeDbtCloud holds one environment and the profiles of its project.
type fakeDbtCloud struct {
	t      *testing.T
	server *httptest.Server

	mu sync.Mutex
	// whether multi-adapter support is enabled for the account
	multiAdapter bool
	profiles     map[int]fakeProfile
	environment  map[string]any
	additional   []int
	calls        []string
	sentBindings [][]any
}

func newFakeDbtCloud(t *testing.T, multiAdapter bool) *fakeDbtCloud {
	t.Helper()
	// Terraform-driven tests only run with TF_ACC set; nothing here reaches a real API.
	t.Setenv("TF_ACC", "1")

	api := &fakeDbtCloud{
		t:            t,
		multiAdapter: multiAdapter,
		profiles: map[int]fakeProfile{
			55: {ConnectionID: 11, CredentialsID: 22},
			56: {ConnectionID: 13, CredentialsID: 24},
			57: {ConnectionID: 14, CredentialsID: 25, MissingCredentials: true},
		},
	}
	api.server = httptest.NewServer(http.HandlerFunc(api.serve))
	t.Cleanup(api.server.Close)
	return api
}

func (a *fakeDbtCloud) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.calls = append(a.calls, r.Method+" "+r.URL.Path)

	var body map[string]any
	if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			a.t.Errorf("%s %s: body is not a JSON object: %s", r.Method, r.URL.Path, raw)
		}
	}

	status, data, message := a.route(r.Method, r.URL.Path, body)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"data": data,
		"status": map[string]any{
			"code":         status,
			"is_success":   status < 300,
			"user_message": message,
		},
	})
}

func (a *fakeDbtCloud) route(method string, path string, body map[string]any) (int, any, string) {
	switch {
	case method == http.MethodPost && path == fakeEnvironmentsPath:
		return a.createEnvironment(body)
	case path == fakeEnvironmentPath && a.environment == nil:
		return 404, nil, "The requested resource was not found. Please check that you have the proper permissions."
	case method == http.MethodGet && path == fakeEnvironmentPath:
		return 200, a.environment, ""
	case method == http.MethodPost && path == fakeEnvironmentPath:
		return a.updateEnvironment(body)
	case method == http.MethodDelete && path == fakeEnvironmentPath:
		a.environment = nil
		a.additional = nil
		return 200, nil, ""
	case path == fakeBindingsPath && (!a.multiAdapter || a.environment == nil):
		return 404, nil, "Not found"
	case method == http.MethodGet && path == fakeBindingsPath:
		if a.environment["type"] != "deployment" {
			return 400, nil, "Connection profiles can only be bound to deployment environments"
		}
		return 200, a.bindings(), ""
	case method == http.MethodPut && path == fakeBindingsPath:
		return a.replaceBindings(body)
	}
	a.t.Errorf("unexpected call to the fake API: %s %s", method, path)
	return 404, nil, "Not found"
}

func intOf(value any) (int, bool) {
	number, isNumber := value.(float64)
	return int(number), isNumber
}

// mirrorProfile copies the connection and the credentials of the primary profile onto the
// environment, as the API does.
func (a *fakeDbtCloud) mirrorProfile(profileID int) {
	profile := a.profiles[profileID]
	a.environment["primary_profile_id"] = profileID
	a.environment["connection_id"] = profile.ConnectionID
	a.environment["credentials_id"] = profile.CredentialsID
	a.environment["extended_attributes_id"] = nil
}

func (a *fakeDbtCloud) createEnvironment(body map[string]any) (int, any, string) {
	a.environment = map[string]any{"id": fakeEnvironmentID, "account_id": 1, "project_id": fakeProjectID}
	a.additional = nil
	a.storeEnvironmentFields(body)

	if profileID, set := intOf(body["primary_profile_id"]); set {
		if _, exists := a.profiles[profileID]; !exists {
			a.environment = nil
			return 404, nil, "The requested resource was not found. Please check that you have the proper permissions."
		}
		a.mirrorProfile(profileID)
	} else {
		// The API creates a profile from the connection and the credentials of the environment.
		connectionID, _ := intOf(body["connection_id"])
		credentialsID, _ := intOf(body["credentials_id"])
		a.profiles[fakeImplicitProfileID] = fakeProfile{ConnectionID: connectionID, CredentialsID: credentialsID}
		a.environment["primary_profile_id"] = fakeImplicitProfileID
		a.environment["connection_id"] = body["connection_id"]
		a.environment["credentials_id"] = body["credentials_id"]
		a.environment["extended_attributes_id"] = body["extended_attributes_id"]
	}
	return 201, a.environment, ""
}

func (a *fakeDbtCloud) updateEnvironment(body map[string]any) (int, any, string) {
	a.storeEnvironmentFields(body)

	currentProfileID, _ := a.environment["primary_profile_id"].(int)
	if profileID, set := intOf(body["primary_profile_id"]); set && profileID != currentProfileID {
		if _, exists := a.profiles[profileID]; !exists {
			return 404, nil, "The requested resource was not found. Please check that you have the proper permissions."
		}
		a.mirrorProfile(profileID)
	} else if !set && currentProfileID != 0 {
		// Without primary_profile_id the environment loses its primary profile, and the
		// API makes a new one from the connection and the credentials of the environment,
		// as it does on create. dbt Cloud was seen doing this.
		a.makeImplicitProfile(body)
	} else {
		// A key that is left out clears the value.
		a.environment["connection_id"] = body["connection_id"]
		a.environment["credentials_id"] = body["credentials_id"]
		a.environment["extended_attributes_id"] = body["extended_attributes_id"]
	}
	return 200, a.environment, ""
}

// makeImplicitProfile creates the profile the API makes for an environment that is
// saved without one, and makes it the primary profile of the environment.
func (a *fakeDbtCloud) makeImplicitProfile(body map[string]any) {
	profileID := fakeImplicitProfileID
	for {
		if _, exists := a.profiles[profileID]; !exists {
			break
		}
		profileID++
	}
	connectionID, _ := intOf(body["connection_id"])
	credentialsID, _ := intOf(body["credentials_id"])
	a.profiles[profileID] = fakeProfile{ConnectionID: connectionID, CredentialsID: credentialsID}
	a.environment["primary_profile_id"] = profileID
	a.environment["connection_id"] = body["connection_id"]
	a.environment["credentials_id"] = body["credentials_id"]
	a.environment["extended_attributes_id"] = body["extended_attributes_id"]
}

// checkNoProfileMade checks that the API did not make a profile of its own.
func (a *fakeDbtCloud) checkNoProfileMade() resource.TestCheckFunc {
	return func(*terraform.State) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		for profileID := range a.profiles {
			if profileID >= fakeImplicitProfileID {
				return fmt.Errorf("the API made profile %d, which Terraform does not manage", profileID)
			}
		}
		return nil
	}
}

func (a *fakeDbtCloud) storeEnvironmentFields(body map[string]any) {
	for _, field := range []string{
		"name", "dbt_version", "type", "use_custom_branch", "custom_branch", "deployment_type",
		"enable_model_query_history", "enable_dbt_state",
	} {
		a.environment[field] = body[field]
	}
	if _, sent := body["enable_model_query_history"]; !sent {
		a.environment["enable_model_query_history"] = false
	}
	if _, sent := body["enable_dbt_state"]; !sent {
		a.environment["enable_dbt_state"] = false
	}
	a.environment["state"] = 1
	if state, sent := intOf(body["state"]); sent {
		a.environment["state"] = state
	}
}

func (a *fakeDbtCloud) bindings() map[string]any {
	primary, _ := a.environment["primary_profile_id"].(int)
	bound := []any{map[string]any{"connection_profile_id": primary, "tag": "default"}}
	for _, profileID := range a.additional {
		bound = append(bound, map[string]any{"connection_profile_id": profileID, "tag": nil})
	}

	warnings := []any{}
	for _, profileID := range append([]int{primary}, a.additional...) {
		if a.profiles[profileID].MissingCredentials {
			warnings = append(warnings, map[string]any{"reason": "missing_credentials", "connection_profile_id": profileID})
		}
	}
	return map[string]any{"connection_profile_bindings": bound, "warnings": warnings}
}

// replaceBindings applies the rules of the PUT endpoint.
func (a *fakeDbtCloud) replaceBindings(body map[string]any) (int, any, string) {
	sent, isList := body["connection_profile_bindings"].([]any)
	if !isList {
		return 400, nil, "connection_profile_bindings is required"
	}
	a.sentBindings = append(a.sentBindings, sent)

	if len(sent) > 2 {
		return 400, nil, "At most 2 connection profiles can be bound to an environment"
	}
	defaults := []int{}
	others := []int{}
	seen := map[int]bool{}
	for _, item := range sent {
		binding, _ := item.(map[string]any)
		profileID, hasID := intOf(binding["connection_profile_id"])
		if !hasID {
			return 400, nil, "connection_profile_id is required"
		}
		if seen[profileID] {
			return 400, nil, "A connection profile can be bound to an environment only once"
		}
		seen[profileID] = true
		switch binding["tag"] {
		case "default":
			defaults = append(defaults, profileID)
		case nil:
			others = append(others, profileID)
		default:
			return 400, nil, "tag must be `default`"
		}
	}
	if len(defaults) != 1 {
		return 400, nil, "Exactly one connection profile binding must have the `default` tag"
	}
	if a.environment["type"] != "deployment" {
		return 400, nil, "Connection profiles can only be bound to deployment environments"
	}
	for profileID := range seen {
		if _, exists := a.profiles[profileID]; !exists {
			return 404, nil, fmt.Sprintf("Connection profiles not found: %d", profileID)
		}
	}

	a.additional = others
	if current, _ := a.environment["primary_profile_id"].(int); current != defaults[0] {
		a.mirrorProfile(defaults[0])
	}
	return 200, a.bindings(), ""
}

// boundProfiles returns the primary profile and the additional profiles the fake holds.
func (a *fakeDbtCloud) boundProfiles() (int, []int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	primary, _ := a.environment["primary_profile_id"].(int)
	return primary, append([]int{}, a.additional...)
}

func (a *fakeDbtCloud) checkBound(wantPrimary int, wantAdditional ...int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		primary, additional := a.boundProfiles()
		if primary != wantPrimary || !reflect.DeepEqual(additional, append([]int{}, wantAdditional...)) {
			return fmt.Errorf("the API has primary profile %d and additional profiles %v, want %d and %v",
				primary, additional, wantPrimary, wantAdditional)
		}
		return nil
	}
}

func (a *fakeDbtCloud) bindingsCalls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	calls := []string{}
	for _, call := range a.calls {
		if strings.HasSuffix(call, "/profile-bindings/") {
			calls = append(calls, call)
		}
	}
	return calls
}

func (a *fakeDbtCloud) checkBindingsNeverCalled() resource.TestCheckFunc {
	return func(*terraform.State) error {
		if calls := a.bindingsCalls(); len(calls) != 0 {
			return fmt.Errorf("the profile bindings endpoint was called: %v", calls)
		}
		return nil
	}
}

// config returns a configuration with one environment. profiles declares the profile ids
// as outputs of other resources, so that they are unknown when the environment is first
// planned, the way ids of dbtcloud_profile resources are.
func (a *fakeDbtCloud) config(environmentBody string) string {
	return fmt.Sprintf(`
provider "dbtcloud" {
  host_url   = %q
  token      = "dummy-token"
  account_id = 1
}

resource "terraform_data" "profile_a" {
  input = 55
}

resource "terraform_data" "profile_b" {
  input = 56
}

resource "dbtcloud_environment" "test" {
  project_id = %d
  name       = "multi-adapter"
  type       = "deployment"
%s
}
`, a.server.URL, fakeProjectID, environmentBody)
}

const (
	profilesAThenB = `
  connection_profiles = [
    { profile_id = terraform_data.profile_a.output, tag = "default" },
    { profile_id = terraform_data.profile_b.output },
  ]`
	profilesBThenA = `
  connection_profiles = [
    { profile_id = terraform_data.profile_b.output, tag = "default" },
    { profile_id = terraform_data.profile_a.output },
  ]`
	profileBOnly = `
  connection_profiles = [
    { profile_id = terraform_data.profile_b.output, tag = "default" },
  ]`
)

func expectAction(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(envResourceName, action)},
	}
}

func checkProfileOf(profile fakeProfile) resource.TestCheckFunc {
	return resource.ComposeTestCheckFunc(
		resource.TestCheckResourceAttr(envResourceName, "connection_id", fmt.Sprint(profile.ConnectionID)),
		resource.TestCheckResourceAttr(envResourceName, "credential_id", fmt.Sprint(profile.CredentialsID)),
		resource.TestCheckNoResourceAttr(envResourceName, "extended_attributes_id"),
		// the primary profile is set through connection_profiles, not primary_profile_id
		resource.TestCheckNoResourceAttr(envResourceName, "primary_profile_id"),
	)
}

func TestConnectionProfiles_Lifecycle(t *testing.T) {
	api := newFakeDbtCloud(t, true)
	profileA, profileB := api.profiles[55], api.profiles[56]

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// profile ids are unknown at plan time here
				Config:           api.config(profilesAThenB),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionCreate),
				Check: resource.ComposeTestCheckFunc(
					api.checkBound(55, 56),
					resource.TestCheckResourceAttr(envResourceName, "id", "1:100"),
					resource.TestCheckResourceAttr(envResourceName, "connection_profiles.#", "2"),
					resource.TestCheckTypeSetElemNestedAttrs(envResourceName, "connection_profiles.*",
						map[string]string{"profile_id": "55", "tag": "default"}),
					resource.TestCheckTypeSetElemNestedAttrs(envResourceName, "connection_profiles.*",
						map[string]string{"profile_id": "56"}),
					checkProfileOf(profileA),
				),
			},
			{
				// the same configuration again: nothing to do
				Config: api.config(profilesAThenB),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// the profiles swap roles: updated in place, and the ids follow the new default
				Config:           api.config(profilesBThenA),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					api.checkBound(56, 55),
					resource.TestCheckTypeSetElemNestedAttrs(envResourceName, "connection_profiles.*",
						map[string]string{"profile_id": "56", "tag": "default"}),
					checkProfileOf(profileB),
				),
			},
			{
				// the additional profile is dropped
				Config:           api.config(profileBOnly),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					api.checkBound(56),
					resource.TestCheckResourceAttr(envResourceName, "connection_profiles.#", "1"),
					checkProfileOf(profileB),
				),
			},
			{
				// and bound again, together with a change to the environment itself
				Config:           api.config(profilesBThenA + "\n  deployment_type = \"production\""),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					api.checkBound(56, 55),
					resource.TestCheckResourceAttr(envResourceName, "deployment_type", "production"),
					checkProfileOf(profileB),
				),
			},
			{
				// connection_profiles removed: the additional profile is unbound, the primary one kept
				Config:           api.config(`  deployment_type = "production"`),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					api.checkBound(56),
					resource.TestCheckNoResourceAttr(envResourceName, "connection_profiles.#"),
					resource.TestCheckResourceAttr(envResourceName, "connection_id", fmt.Sprint(profileB.ConnectionID)),
				),
			},
			{
				ResourceName:      envResourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// Bindings changed outside of Terraform are detected and put back.
func TestConnectionProfiles_DriftIsCorrected(t *testing.T) {
	api := newFakeDbtCloud(t, true)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.config(profilesAThenB),
				Check:  api.checkBound(55, 56),
			},
			{
				PreConfig: func() {
					// someone unbinds the additional profile and switches the default one in dbt Cloud
					api.mu.Lock()
					defer api.mu.Unlock()
					api.additional = nil
					api.mirrorProfile(56)
				},
				Config:           api.config(profilesAThenB),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					api.checkBound(55, 56),
					checkProfileOf(api.profiles[55]),
				),
			},
		},
	})
}

func TestConnectionProfiles_MigrationFromAndToPrimaryProfileID(t *testing.T) {
	api := newFakeDbtCloud(t, true)
	profileA, profileB := api.profiles[55], api.profiles[56]

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.config(`  primary_profile_id = terraform_data.profile_a.output`),
				Check: resource.ComposeTestCheckFunc(
					api.checkBound(55),
					api.checkBindingsNeverCalled(),
					resource.TestCheckResourceAttr(envResourceName, "primary_profile_id", "55"),
					resource.TestCheckResourceAttr(envResourceName, "connection_id", fmt.Sprint(profileA.ConnectionID)),
				),
			},
			{
				// to connection_profiles with the same primary profile: in place, not replaced
				Config:           api.config(profilesAThenB),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					api.checkBound(55, 56),
					api.checkNoProfileMade(),
					resource.TestCheckResourceAttr(envResourceName, "id", "1:100"),
					checkProfileOf(profileA),
				),
			},
			{
				// back to primary_profile_id, with the other profile
				Config:           api.config(`  primary_profile_id = terraform_data.profile_b.output`),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					api.checkBound(56),
					resource.TestCheckResourceAttr(envResourceName, "primary_profile_id", "56"),
					resource.TestCheckNoResourceAttr(envResourceName, "connection_profiles.#"),
					resource.TestCheckResourceAttr(envResourceName, "connection_id", fmt.Sprint(profileB.ConnectionID)),
					resource.TestCheckResourceAttr(envResourceName, "credential_id", fmt.Sprint(profileB.CredentialsID)),
				),
			},
			{
				// and to connection_profiles with a different primary profile
				Config:           api.config(profilesAThenB),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					api.checkBound(55, 56),
					api.checkNoProfileMade(),
					checkProfileOf(profileA),
				),
			},
		},
	})
}

// A profile that cannot run is still bound: the API answers with a warning, not an error.
func TestConnectionProfiles_WarningsDoNotFailTheApply(t *testing.T) {
	api := newFakeDbtCloud(t, true)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.config(`
  connection_profiles = [
    { profile_id = terraform_data.profile_a.output, tag = "default" },
    { profile_id = 57 },
  ]`),
				Check: resource.ComposeTestCheckFunc(
					api.checkBound(55, 57),
					resource.TestCheckResourceAttr(envResourceName, "connection_profiles.#", "2"),
				),
			},
		},
	})
}

// Accounts without multi-adapter support get 404 from the bindings endpoint.
func TestConnectionProfiles_MultiAdapterNotEnabled(t *testing.T) {
	t.Run("an environment without connection_profiles calls the endpoint only on import", func(t *testing.T) {
		api := newFakeDbtCloud(t, false)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: api.config(`
  connection_id = 11
  credential_id = 22`),
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(envResourceName, "connection_id", "11"),
						resource.TestCheckNoResourceAttr(envResourceName, "primary_profile_id"),
						resource.TestCheckNoResourceAttr(envResourceName, "connection_profiles.#"),
					),
				},
				{
					Config: api.config(`
  connection_id   = 11
  credential_id   = 22
  deployment_type = "staging"`),
					ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				},
				{
					Config: api.config(`  primary_profile_id = terraform_data.profile_a.output`),
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(envResourceName, "primary_profile_id", "55"),
						api.checkBindingsNeverCalled(),
					),
				},
				{
					ResourceName:            envResourceName,
					ImportState:             true,
					ImportStateVerify:       true,
					ImportStateVerifyIgnore: []string{"primary_profile_id"},
				},
				{
					// one more refresh and plan after the import: the only call to the
					// endpoint is the one of the import, which looks for an additional profile
					Config: api.config(`  primary_profile_id = terraform_data.profile_a.output`),
					Check: func(*terraform.State) error {
						want := []string{"GET " + fakeBindingsPath}
						if calls := api.bindingsCalls(); !reflect.DeepEqual(calls, want) {
							return fmt.Errorf("calls to the profile bindings endpoint: %v, want %v", calls, want)
						}
						return nil
					},
				},
			},
		})
	})

	t.Run("turned off after the profiles were bound: the environment is still managed", func(t *testing.T) {
		api := newFakeDbtCloud(t, true)
		turnOff := func() {
			api.mu.Lock()
			defer api.mu.Unlock()
			api.multiAdapter = false
		}

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: api.config(profilesAThenB),
					Check:  api.checkBound(55, 56),
				},
				{
					// the same configuration: nothing to do, and no error
					PreConfig: turnOff,
					Config:    api.config(profilesAThenB),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					},
				},
				{
					// a change to the environment itself is applied
					Config:           api.config(profilesAThenB + "\n  deployment_type = \"production\""),
					ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(envResourceName, "deployment_type", "production"),
						resource.TestCheckResourceAttr(envResourceName, "connection_profiles.#", "2"),
					),
				},
				{
					// other profiles cannot be bound
					Config:      api.config(profilesBThenA + "\n  deployment_type = \"production\""),
					ExpectError: regexp.MustCompile(`(?s)Error binding the connection profiles.*multi-adapter\s+support`),
				},
				{
					// connection_profiles can be removed
					Config:           api.config(`  deployment_type = "production"`),
					ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckNoResourceAttr(envResourceName, "connection_profiles.#"),
						resource.TestCheckResourceAttr(envResourceName, "connection_id", fmt.Sprint(api.profiles[55].ConnectionID)),
					),
				},
			},
		})
	})

	t.Run("connection_profiles fails with an explanation", func(t *testing.T) {
		api := newFakeDbtCloud(t, false)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config:      api.config(profilesAThenB),
					ExpectError: regexp.MustCompile(`(?s)Error binding the connection profiles.*multi-adapter\s+support`),
				},
			},
		})
	})
}

func TestConnectionProfiles_InvalidConfigurationsFailAtPlan(t *testing.T) {
	testCases := map[string]struct {
		body      string
		wantError string
	}{
		"with connection_id": {
			body: profilesAThenB + `
  connection_id = 11`,
			wantError: `Conflicting profile and direct field configuration`,
		},
		"with credential_id": {
			body: profilesAThenB + `
  credential_id = 22`,
			wantError: `Conflicting profile and direct field configuration`,
		},
		"with extended_attributes_id": {
			body: profilesAThenB + `
  extended_attributes_id = 33`,
			wantError: `Conflicting profile and direct field configuration`,
		},
		"with primary_profile_id": {
			body: profilesAThenB + `
  primary_profile_id = 55`,
			wantError: `primary_profile_id and connection_profiles cannot both be set`,
		},
		"no default profile": {
			body: `
  connection_profiles = [
    { profile_id = 55 },
    { profile_id = 56 },
  ]`,
			wantError: `Exactly one connection profile must have tag = "default", got 0`,
		},
		"two default profiles": {
			body: `
  connection_profiles = [
    { profile_id = 55, tag = "default" },
    { profile_id = 56, tag = "default" },
  ]`,
			wantError: `Exactly one connection profile must have tag = "default", got 2`,
		},
		"empty list": {
			body:      `  connection_profiles = []`,
			wantError: `Exactly one connection profile must have tag = "default", got 0`,
		},
		"three profiles": {
			body: `
  connection_profiles = [
    { profile_id = 55, tag = "default" },
    { profile_id = 56 },
    { profile_id = 57 },
  ]`,
			wantError: `At most 2 connection profiles can be bound to an environment, got 3`,
		},
		"same profile twice": {
			body: `
  connection_profiles = [
    { profile_id = 55, tag = "default" },
    { profile_id = 55 },
  ]`,
			wantError: `Connection profile 55 is listed more than once`,
		},
		"unknown tag": {
			body: `
  connection_profiles = [
    { profile_id = 55, tag = "default" },
    { profile_id = 56, tag = "additional" },
  ]`,
			wantError: `(?s)connection_profiles.*tag value must be one of: \["default"\]`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			api := newFakeDbtCloud(t, true)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      api.config(tc.body),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(strings.ReplaceAll(tc.wantError, " ", `\s+`)),
					},
				},
			})

			api.mu.Lock()
			defer api.mu.Unlock()
			if len(api.calls) != 0 {
				t.Errorf("an invalid configuration reached the API: %v", api.calls)
			}
		})
	}
}

func TestConnectionProfiles_DevelopmentEnvironmentFailsAtPlan(t *testing.T) {
	api := newFakeDbtCloud(t, true)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "dbtcloud" {
  host_url   = %q
  token      = "dummy-token"
  account_id = 1
}

resource "dbtcloud_environment" "test" {
  project_id = %d
  name       = "dev"
  type       = "development"
  connection_profiles = [
    { profile_id = 55, tag = "default" },
  ]
}
`, api.server.URL, fakeProjectID),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`only\s+be\s+set\s+on\s+environments\s+of\s+type\s+deployment`),
			},
		},
	})
}

func TestConnectionProfiles_DataSource(t *testing.T) {
	dataSource := fmt.Sprintf(`
data "dbtcloud_environment" "test" {
  project_id     = %d
  environment_id = dbtcloud_environment.test.environment_id
}
`, fakeProjectID)

	t.Run("returns the bound profiles", func(t *testing.T) {
		api := newFakeDbtCloud(t, true)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: api.config(profilesAThenB) + dataSource,
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(envDataSourceName, "primary_profile_id", "55"),
						resource.TestCheckResourceAttr(envDataSourceName, "connection_profiles.#", "2"),
						resource.TestCheckTypeSetElemNestedAttrs(envDataSourceName, "connection_profiles.*",
							map[string]string{"profile_id": "55", "tag": "default"}),
						resource.TestCheckTypeSetElemNestedAttrs(envDataSourceName, "connection_profiles.*",
							map[string]string{"profile_id": "56"}),
					),
				},
			},
		})
	})

	t.Run("is null when multi-adapter support is not enabled", func(t *testing.T) {
		api := newFakeDbtCloud(t, false)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: api.config(`  primary_profile_id = terraform_data.profile_a.output`) + dataSource,
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(envDataSourceName, "primary_profile_id", "55"),
						resource.TestCheckNoResourceAttr(envDataSourceName, "connection_profiles.#"),
					),
				},
			},
		})
	})
}

// profilesAThenBLiteral binds profile 55 as the default and 56 as the additional profile,
// with the ids written out. An import test plans in a new working directory where the
// terraform_data resources do not exist yet, so the ids must not depend on them.
const profilesAThenBLiteral = `
  connection_profiles = [
    { profile_id = 55, tag = "default" },
    { profile_id = 56 },
  ]`

// Importing an environment whose profiles are bound gives the same state as creating it.
func TestConnectionProfiles_ImportStateMatchesCreatedState(t *testing.T) {
	api := newFakeDbtCloud(t, true)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.config(profilesAThenBLiteral),
				Check: resource.ComposeTestCheckFunc(
					api.checkBound(55, 56),
					resource.TestCheckResourceAttr(envResourceName, "connection_profiles.#", "2"),
				),
			},
			{
				// no ImportStateVerifyIgnore: connection_profiles must be imported too
				ResourceName:      envResourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// Importing an environment with an import block and the configuration that created it
// plans nothing besides the import.
func TestConnectionProfiles_ImportBlockPlansNoChange(t *testing.T) {
	api := newFakeDbtCloud(t, true)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: api.config(profilesAThenBLiteral),
				Check:  api.checkBound(55, 56),
			},
			{
				// fails when the plan that imports the environment also updates it
				Config:          api.config(profilesAThenBLiteral),
				ResourceName:    envResourceName,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
			},
		},
	})
}
