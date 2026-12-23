package dbt_cloud

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
)

type EnvironmentResponse struct {
	Data   Environment    `json:"data"`
	Status ResponseStatus `json:"status"`
}

type Environment struct {
	ID                           *int                 `json:"id,omitempty"`
	State                        int                  `json:"state,omitempty"`
	Account_Id                   int64                `json:"account_id"`
	Project_Id                   int                  `json:"project_id"`
	Credential_Id                *int                 `json:"credentials_id,omitempty"`
	Name                         string               `json:"name"`
	Dbt_Version                  string               `json:"dbt_version"`
	Type                         string               `json:"type"`
	Use_Custom_Branch            bool                 `json:"use_custom_branch"`
	Custom_Branch                *string              `json:"custom_branch"`
	Environment_Id               *int                 `json:"-"` //TODO: check why this is here
	Support_Docs                 bool                 `json:"supports_docs"`
	Created_At                   *string              `json:"created_at"`
	Updated_At                   *string              `json:"updated_at"`
	Project                      Project              `json:"project"`
	Jobs                         *string              `json:"jobs"`
	Credentials                  *SnowflakeCredential `json:"credentials"`
	Custom_Environment_Variables *string              `json:"custom_environment_variables"`
	DeploymentType               *string              `json:"deployment_type,omitempty"`
	ExtendedAttributesID         *int                 `json:"extended_attributes_id,omitempty"`
	ConnectionID                 *int                 `json:"connection_id,omitempty"`
	EnableModelQueryHistory      bool                 `json:"enable_model_query_history,omitempty"`
	EnableDbtState               *bool                `json:"enable_dbt_state,omitempty"`
	PrimaryProfileID             *int                 `json:"primary_profile_id,omitempty"`
}

// CreateEnvironmentRequest holds the values of a new environment. A zero CredentialID,
// ExtendedAttributesID, ConnectionID or PrimaryProfileID, and an empty CustomBranch or
// DeploymentType, mean that the value is not set and is left out of the request.
type CreateEnvironmentRequest struct {
	IsActive                bool
	ProjectID               int
	Name                    string
	DbtVersion              string
	Type                    string
	UseCustomBranch         bool
	CustomBranch            string
	CredentialID            int
	DeploymentType          string
	ExtendedAttributesID    int
	ConnectionID            int
	EnableModelQueryHistory bool
	PrimaryProfileID        int
	EnableDbtState          *bool
}

func (r CreateEnvironmentRequest) toEnvironment(accountID int64) Environment {
	state := STATE_ACTIVE
	if !r.IsActive {
		state = STATE_DELETED
	}

	environment := Environment{
		State:                   state,
		Account_Id:              accountID,
		Project_Id:              r.ProjectID,
		Name:                    r.Name,
		Dbt_Version:             r.DbtVersion,
		Type:                    r.Type,
		Use_Custom_Branch:       r.UseCustomBranch,
		EnableModelQueryHistory: r.EnableModelQueryHistory,
		EnableDbtState:          r.EnableDbtState,
	}
	if r.CredentialID != 0 {
		environment.Credential_Id = &r.CredentialID
	}
	if r.CustomBranch != "" {
		environment.Custom_Branch = &r.CustomBranch
	}
	if r.DeploymentType != "" {
		environment.DeploymentType = &r.DeploymentType
	}
	if r.ExtendedAttributesID != 0 {
		environment.ExtendedAttributesID = &r.ExtendedAttributesID
	}
	if r.ConnectionID != 0 {
		environment.ConnectionID = &r.ConnectionID
	}
	if r.PrimaryProfileID != 0 {
		environment.PrimaryProfileID = &r.PrimaryProfileID
	}
	return environment
}

func (c *Client) environmentsURL(projectID int) string {
	return c.BuildAccountV3URL("projects", projectID, "environments")
}

func (c *Client) environmentURL(projectID int, environmentID int) string {
	return c.BuildAccountV3URL("projects", projectID, "environments", environmentID)
}

// sendEnvironmentRequest sends a request to an environment endpoint and decodes the
// environment in the response. A nil payload sends no body.
func (c *Client) sendEnvironmentRequest(method string, url string, payload *Environment) (*Environment, error) {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}

	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, err
	}

	responseBody, err := c.doRequestWithRetry(req)
	if err != nil {
		return nil, err
	}

	environmentResponse := EnvironmentResponse{}
	if err := json.Unmarshal(responseBody, &environmentResponse); err != nil {
		return nil, err
	}
	return &environmentResponse.Data, nil
}

func (c *Client) GetEnvironment(projectId int, environmentId int) (*Environment, error) {
	environment, err := c.sendEnvironmentRequest(http.MethodGet, c.environmentURL(projectId, environmentId), nil)
	if err != nil {
		return nil, err
	}

	environment.Environment_Id = &environmentId
	return environment, nil
}

func (c *Client) CreateEnvironment(request CreateEnvironmentRequest) (*Environment, error) {
	newEnvironment := request.toEnvironment(c.AccountID)

	environment, err := c.sendEnvironmentRequest(http.MethodPost, c.environmentsURL(request.ProjectID), &newEnvironment)
	if err != nil {
		return nil, err
	}

	environment.Environment_Id = environment.ID
	return environment, nil
}

func (c *Client) UpdateEnvironment(
	projectId int,
	environmentId int,
	environment Environment,
) (*Environment, error) {
	// we don't send the environment details in the update request, just the credential_id
	environment.Credentials = nil

	updated, err := c.sendEnvironmentRequest(http.MethodPost, c.environmentURL(projectId, environmentId), &environment)
	if err != nil {
		return nil, err
	}

	updated.Environment_Id = updated.ID
	return updated, nil
}

func (c *Client) DeleteEnvironment(projectId, environmentId int) error {
	req, err := http.NewRequest(http.MethodDelete, c.environmentURL(projectId, environmentId), nil)
	if err != nil {
		return err
	}

	_, err = c.doRequestWithRetry(req)
	return err
}
