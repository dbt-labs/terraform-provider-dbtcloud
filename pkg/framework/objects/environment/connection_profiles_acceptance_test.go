package environment_test

import (
	"fmt"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/framework/acctest_helper"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const envTestResource = "dbtcloud_environment.test_env"

// The profile bindings endpoint only exists for accounts with multi-adapter support, so
// these tests run only when DBT_ACCEPTANCE_TEST_MULTI_ADAPTER is set.
func skipWithoutMultiAdapter(t *testing.T) {
	t.Helper()
	if os.Getenv("DBT_ACCEPTANCE_TEST_MULTI_ADAPTER") == "" {
		t.Skip("Skipping connection_profiles acceptance tests as DBT_ACCEPTANCE_TEST_MULTI_ADAPTER is not set")
	}
}

func expectEnvironmentAction(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(envTestResource, action)},
	}
}

func TestAccDbtCloudEnvironmentResourceConnectionProfiles(t *testing.T) {
	skipWithoutMultiAdapter(t)

	projectName := strings.ToUpper(acctest.RandStringFromCharSet(10, acctest.CharSetAlpha))
	environmentName := strings.ToUpper(acctest.RandStringFromCharSet(10, acctest.CharSetAlpha))
	config := func(environmentBody string) string {
		return testAccDbtCloudEnvironmentConnectionProfilesConfig(projectName, environmentName, environmentBody)
	}

	const (
		aThenB = `
  connection_profiles = [
    { profile_id = dbtcloud_profile.profile_a.profile_id, tag = "default" },
    { profile_id = dbtcloud_profile.profile_b.profile_id },
  ]`
		bThenA = `
  connection_profiles = [
    { profile_id = dbtcloud_profile.profile_b.profile_id, tag = "default" },
    { profile_id = dbtcloud_profile.profile_a.profile_id },
  ]`
		bOnly = `
  connection_profiles = [
    { profile_id = dbtcloud_profile.profile_b.profile_id, tag = "default" },
  ]`
		// With connection_profiles removed the environment keeps its primary profile in dbt
		// Cloud but no longer refers to it in the configuration. depends_on keeps the
		// destroy order: the environment goes before the profile it still uses.
		removed = `
  depends_on = [dbtcloud_profile.profile_a, dbtcloud_profile.profile_b]`
		dataSource = `
data "dbtcloud_environment" "test_env" {
  project_id     = dbtcloud_project.test_project.id
  environment_id = dbtcloud_environment.test_env.environment_id
}
`
	)

	// After each apply the test framework plans again and fails on a non-empty plan, so
	// every step below also checks that there is no drift.
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest_helper.TestAccPreCheck(t) },
		ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckDbtCloudEnvironmentDestroy,
		Steps: []resource.TestStep{
			{
				Config: config(aThenB) + dataSource,
				Check: resource.ComposeTestCheckFunc(
					testAccCheckDbtCloudEnvironmentExists(envTestResource),
					resource.TestCheckResourceAttr(envTestResource, "connection_profiles.#", "2"),
					resource.TestCheckTypeSetElemAttrPair(envTestResource, "connection_profiles.*.profile_id", "dbtcloud_profile.profile_a", "profile_id"),
					resource.TestCheckTypeSetElemAttrPair(envTestResource, "connection_profiles.*.profile_id", "dbtcloud_profile.profile_b", "profile_id"),
					resource.TestCheckResourceAttrPair(envTestResource, "connection_id", "dbtcloud_global_connection.conn_a", "id"),
					resource.TestCheckNoResourceAttr(envTestResource, "primary_profile_id"),
				),
			},
			{
				// the data source is read after the bindings exist
				Config: config(aThenB) + dataSource,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("data.dbtcloud_environment.test_env", "connection_profiles.#", "2"),
					resource.TestCheckResourceAttrPair("data.dbtcloud_environment.test_env", "primary_profile_id", "dbtcloud_profile.profile_a", "profile_id"),
				),
			},
			{
				// an additional profile is bound, so the import reads connection_profiles too
				ResourceName:      envTestResource,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// the profiles swap roles: in place, and the connection follows the default profile
				Config:           config(bThenA),
				ConfigPlanChecks: expectEnvironmentAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(envTestResource, "connection_profiles.#", "2"),
					resource.TestCheckResourceAttrPair(envTestResource, "connection_id", "dbtcloud_global_connection.conn_b", "id"),
				),
			},
			{
				Config:           config(bOnly),
				ConfigPlanChecks: expectEnvironmentAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(envTestResource, "connection_profiles.#", "1"),
					resource.TestCheckResourceAttrPair(envTestResource, "connection_id", "dbtcloud_global_connection.conn_b", "id"),
				),
			},
			{
				Config:           config(aThenB),
				ConfigPlanChecks: expectEnvironmentAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(envTestResource, "connection_profiles.#", "2"),
					resource.TestCheckResourceAttrPair(envTestResource, "connection_id", "dbtcloud_global_connection.conn_a", "id"),
				),
			},
			{
				// connection_profiles removed: the additional profile is unbound, the primary one kept
				Config:           config(removed),
				ConfigPlanChecks: expectEnvironmentAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckNoResourceAttr(envTestResource, "connection_profiles.#"),
					resource.TestCheckResourceAttrPair(envTestResource, "connection_id", "dbtcloud_global_connection.conn_a", "id"),
				),
			},
			{
				// only the primary profile is left in dbt Cloud
				Config: config(removed) + dataSource,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("data.dbtcloud_environment.test_env", "connection_profiles.#", "1"),
					resource.TestCheckResourceAttrPair("data.dbtcloud_environment.test_env", "primary_profile_id", "dbtcloud_profile.profile_a", "profile_id"),
				),
			},
		},
	})
}

func TestAccDbtCloudEnvironmentResourceConnectionProfilesMigration(t *testing.T) {
	skipWithoutMultiAdapter(t)

	projectName := strings.ToUpper(acctest.RandStringFromCharSet(10, acctest.CharSetAlpha))
	environmentName := strings.ToUpper(acctest.RandStringFromCharSet(10, acctest.CharSetAlpha))
	config := func(environmentBody string) string {
		return testAccDbtCloudEnvironmentConnectionProfilesConfig(projectName, environmentName, environmentBody)
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest_helper.TestAccPreCheck(t) },
		ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckDbtCloudEnvironmentDestroy,
		Steps: []resource.TestStep{
			{
				Config: config(`  primary_profile_id = dbtcloud_profile.profile_a.profile_id`),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrPair(envTestResource, "primary_profile_id", "dbtcloud_profile.profile_a", "profile_id"),
					resource.TestCheckResourceAttrPair(envTestResource, "connection_id", "dbtcloud_global_connection.conn_a", "id"),
				),
			},
			{
				// from primary_profile_id to connection_profiles: in place
				Config: config(`
  connection_profiles = [
    { profile_id = dbtcloud_profile.profile_a.profile_id, tag = "default" },
    { profile_id = dbtcloud_profile.profile_b.profile_id },
  ]`),
				ConfigPlanChecks: expectEnvironmentAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(envTestResource, "connection_profiles.#", "2"),
					resource.TestCheckNoResourceAttr(envTestResource, "primary_profile_id"),
					resource.TestCheckResourceAttrPair(envTestResource, "connection_id", "dbtcloud_global_connection.conn_a", "id"),
				),
			},
			{
				// and back, to the other profile
				Config:           config(`  primary_profile_id = dbtcloud_profile.profile_b.profile_id`),
				ConfigPlanChecks: expectEnvironmentAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckNoResourceAttr(envTestResource, "connection_profiles.#"),
					resource.TestCheckResourceAttrPair(envTestResource, "primary_profile_id", "dbtcloud_profile.profile_b", "profile_id"),
					resource.TestCheckResourceAttrPair(envTestResource, "connection_id", "dbtcloud_global_connection.conn_b", "id"),
				),
			},
		},
	})
}

// Moving from primary_profile_id to connection_profiles leaves no profile behind: the
// project still has only the two profiles of the configuration.
func TestAccDbtCloudEnvironmentResourceConnectionProfilesMigrationCreatesNoProfile(t *testing.T) {
	skipWithoutMultiAdapter(t)

	projectName := strings.ToUpper(acctest.RandStringFromCharSet(10, acctest.CharSetAlpha))
	environmentName := strings.ToUpper(acctest.RandStringFromCharSet(10, acctest.CharSetAlpha))
	config := func(environmentBody string) string {
		return testAccDbtCloudEnvironmentConnectionProfilesConfig(projectName, environmentName, environmentBody)
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest_helper.TestAccPreCheck(t) },
		ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckDbtCloudEnvironmentDestroy,
		Steps: []resource.TestStep{
			{
				Config: config(`  primary_profile_id = dbtcloud_profile.profile_a.profile_id`),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrPair(envTestResource, "primary_profile_id", "dbtcloud_profile.profile_a", "profile_id"),
					testAccCheckProjectHasOnlyConfiguredProfiles(),
				),
			},
			{
				// to connection_profiles, with the other profile as the default
				Config: config(`
  connection_profiles = [
    { profile_id = dbtcloud_profile.profile_b.profile_id, tag = "default" },
  ]`),
				ConfigPlanChecks: expectEnvironmentAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrPair(envTestResource, "connection_id", "dbtcloud_global_connection.conn_b", "id"),
					testAccCheckEnvironmentPrimaryProfileIs("dbtcloud_profile.profile_b"),
					testAccCheckProjectHasOnlyConfiguredProfiles(),
				),
			},
		},
	})
}

// Moving to connection_profiles the way most configurations will: the current primary
// profile stays the default and a second profile is added. No profile may appear in the
// project during that apply.
func TestAccDbtCloudEnvironmentResourceConnectionProfilesTypicalMigrationCreatesNoProfile(t *testing.T) {
	skipWithoutMultiAdapter(t)

	const aThenB = `
  connection_profiles = [
    { profile_id = dbtcloud_profile.profile_a.profile_id, tag = "default" },
    { profile_id = dbtcloud_profile.profile_b.profile_id },
  ]`

	testCases := map[string]string{
		// the environment already uses profile A
		"from primary_profile_id": `  primary_profile_id = dbtcloud_profile.profile_a.profile_id`,
		// the environment never used profiles: dbt Cloud made one for it, which
		// Terraform does not manage
		"from connection_id and credential_id": `
  connection_id = dbtcloud_global_connection.conn_a.id
  credential_id = dbtcloud_snowflake_credential.test_credential.credential_id`,
	}

	for name, before := range testCases {
		t.Run(name, func(t *testing.T) {
			projectName := strings.ToUpper(acctest.RandStringFromCharSet(10, acctest.CharSetAlpha))
			environmentName := strings.ToUpper(acctest.RandStringFromCharSet(10, acctest.CharSetAlpha))
			config := func(environmentBody string) string {
				return testAccDbtCloudEnvironmentConnectionProfilesConfig(projectName, environmentName, environmentBody)
			}
			var profilesBefore []int

			resource.ParallelTest(t, resource.TestCase{
				PreCheck:                 func() { acctest_helper.TestAccPreCheck(t) },
				ProtoV6ProviderFactories: acctest_helper.TestAccProtoV6ProviderFactories,
				CheckDestroy:             testAccCheckDbtCloudEnvironmentDestroy,
				Steps: []resource.TestStep{
					{
						Config: config(before),
						Check: func(s *terraform.State) (err error) {
							profilesBefore, err = profilesInProjectOf(s)
							return err
						},
					},
					{
						Config:           config(aThenB),
						ConfigPlanChecks: expectEnvironmentAction(plancheck.ResourceActionUpdate),
						Check: resource.ComposeTestCheckFunc(
							resource.TestCheckResourceAttr(envTestResource, "connection_profiles.#", "2"),
							resource.TestCheckResourceAttrPair(envTestResource, "connection_id", "dbtcloud_global_connection.conn_a", "id"),
							testAccCheckEnvironmentPrimaryProfileIs("dbtcloud_profile.profile_a"),
							func(s *terraform.State) error {
								profilesAfter, err := profilesInProjectOf(s)
								if err != nil {
									return err
								}
								if !reflect.DeepEqual(profilesAfter, profilesBefore) {
									return fmt.Errorf("the project had profiles %v before the migration and %v after it", profilesBefore, profilesAfter)
								}
								return nil
							},
						),
					},
				},
			})
		})
	}
}

// profilesInProjectOf returns, sorted, the ids of the profiles that dbt Cloud has in the
// project of the environment.
func profilesInProjectOf(s *terraform.State) ([]int, error) {
	environment, ok := s.RootModule().Resources[envTestResource]
	if !ok {
		return nil, fmt.Errorf("%s not found in the state", envTestResource)
	}
	projectID, err := strconv.Atoi(environment.Primary.Attributes["project_id"])
	if err != nil {
		return nil, fmt.Errorf("project_id of %s: %w", envTestResource, err)
	}

	client, err := acctest_helper.SharedClient()
	if err != nil {
		return nil, err
	}
	profiles, err := client.GetAllProfiles(projectID)
	if err != nil {
		return nil, err
	}
	ids := []int{}
	for _, profile := range profiles {
		if profile.ID != nil {
			ids = append(ids, *profile.ID)
		}
	}
	sort.Ints(ids)
	return ids, nil
}

// testAccCheckProjectHasOnlyConfiguredProfiles checks that the project of the environment
// has exactly the profiles of the dbtcloud_profile resources in the state.
func testAccCheckProjectHasOnlyConfiguredProfiles() resource.TestCheckFunc {
	return func(s *terraform.State) error {
		environment, ok := s.RootModule().Resources[envTestResource]
		if !ok {
			return fmt.Errorf("%s not found in the state", envTestResource)
		}
		projectID, err := strconv.Atoi(environment.Primary.Attributes["project_id"])
		if err != nil {
			return fmt.Errorf("project_id of %s: %w", envTestResource, err)
		}

		want := []int{}
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "dbtcloud_profile" {
				continue
			}
			profileID, err := strconv.Atoi(rs.Primary.Attributes["profile_id"])
			if err != nil {
				return fmt.Errorf("profile_id of a dbtcloud_profile: %w", err)
			}
			want = append(want, profileID)
		}

		client, err := acctest_helper.SharedClient()
		if err != nil {
			return err
		}
		profiles, err := client.GetAllProfiles(projectID)
		if err != nil {
			return err
		}
		got := []int{}
		for _, profile := range profiles {
			if profile.ID != nil {
				got = append(got, *profile.ID)
			}
		}

		sort.Ints(want)
		sort.Ints(got)
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("project %d has profiles %v, want only the configured profiles %v", projectID, got, want)
		}
		return nil
	}
}

// testAccCheckEnvironmentPrimaryProfileIs checks, in dbt Cloud, that the primary profile of
// the environment is the one of profileResource.
func testAccCheckEnvironmentPrimaryProfileIs(profileResource string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		environment, ok := s.RootModule().Resources[envTestResource]
		if !ok {
			return fmt.Errorf("%s not found in the state", envTestResource)
		}
		profile, ok := s.RootModule().Resources[profileResource]
		if !ok {
			return fmt.Errorf("%s not found in the state", profileResource)
		}
		projectID, err := strconv.Atoi(environment.Primary.Attributes["project_id"])
		if err != nil {
			return err
		}
		environmentID, err := strconv.Atoi(environment.Primary.Attributes["environment_id"])
		if err != nil {
			return err
		}
		wantProfileID, err := strconv.Atoi(profile.Primary.Attributes["profile_id"])
		if err != nil {
			return err
		}

		client, err := acctest_helper.SharedClient()
		if err != nil {
			return err
		}
		read, err := client.GetEnvironment(projectID, environmentID)
		if err != nil {
			return err
		}
		if read.PrimaryProfileID == nil || *read.PrimaryProfileID != wantProfileID {
			return fmt.Errorf("environment %d has primary profile %v, want %d", environmentID, read.PrimaryProfileID, wantProfileID)
		}
		return nil
	}
}

// testAccDbtCloudEnvironmentConnectionProfilesConfig creates a project with two profiles
// and one deployment environment whose remaining attributes are environmentBody.
func testAccDbtCloudEnvironmentConnectionProfilesConfig(projectName, environmentName, environmentBody string) string {
	return fmt.Sprintf(`
resource "dbtcloud_project" "test_project" {
  name = "%[1]s"
}

resource "dbtcloud_global_connection" "conn_a" {
  name = "env_connection_profiles_conn_a_%[1]s"

  snowflake = {
    account   = "test-account"
    warehouse = "test-warehouse"
    database  = "test-database"
  }
}

resource "dbtcloud_global_connection" "conn_b" {
  name = "env_connection_profiles_conn_b_%[1]s"

  snowflake = {
    account   = "test-account"
    warehouse = "test-warehouse"
    database  = "test-database"
  }
}

resource "dbtcloud_snowflake_credential" "test_credential" {
  is_active   = true
  project_id  = dbtcloud_project.test_project.id
  auth_type   = "password"
  database    = "test-database"
  role        = "test-role"
  warehouse   = "test-warehouse"
  schema      = "test_schema"
  user        = "test-user"
  password    = "test-password"
  num_threads = 3
}

resource "dbtcloud_profile" "profile_a" {
  project_id     = dbtcloud_project.test_project.id
  key            = "profile_a_%[1]s"
  connection_id  = dbtcloud_global_connection.conn_a.id
  credentials_id = dbtcloud_snowflake_credential.test_credential.credential_id
}

resource "dbtcloud_profile" "profile_b" {
  project_id     = dbtcloud_project.test_project.id
  key            = "profile_b_%[1]s"
  connection_id  = dbtcloud_global_connection.conn_b.id
  credentials_id = dbtcloud_snowflake_credential.test_credential.credential_id
}

resource "dbtcloud_environment" "test_env" {
  name            = "%[2]s"
  type            = "deployment"
  dbt_version     = "latest"
  project_id      = dbtcloud_project.test_project.id
  deployment_type = "production"
%[3]s
}
`, projectName, environmentName, environmentBody)
}
