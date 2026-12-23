package dbt_cloud

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// ProfileBindingTagDefault marks the binding of an environment's primary profile.
const ProfileBindingTagDefault = "default"

// ProfileBinding is a connection profile bound to an environment. The binding tagged
// `default` is the environment's primary profile; an additional binding has no tag.
type ProfileBinding struct {
	ConnectionProfileID int    `json:"connection_profile_id"`
	Tag                 string `json:"tag,omitempty"`
}

// IsDefault reports whether the binding is the one of the environment's primary profile.
func (b ProfileBinding) IsDefault() bool {
	return b.Tag == ProfileBindingTagDefault
}

// ProfileRunWarning says why a connection profile bound to an environment cannot run.
type ProfileRunWarning struct {
	Reason              string `json:"reason"`
	ConnectionProfileID int    `json:"connection_profile_id"`
}

// EnvironmentProfileBindings holds the connection profiles bound to an environment, and
// why they cannot run. Warnings do not prevent the bindings from being saved.
type EnvironmentProfileBindings struct {
	Bindings []ProfileBinding    `json:"connection_profile_bindings"`
	Warnings []ProfileRunWarning `json:"warnings"`
}

type environmentProfileBindingsResponse struct {
	Data EnvironmentProfileBindings `json:"data"`
}

type environmentProfileBindingsRequest struct {
	Bindings []ProfileBinding `json:"connection_profile_bindings"`
}

func (c *Client) environmentProfileBindingsURL(projectID int, environmentID int) string {
	return c.BuildAccountV3URL("projects", projectID, "environments", environmentID, "profile-bindings")
}

// GetEnvironmentProfileBindings returns the connection profiles bound to a deployment
// environment. The endpoint answers 404 when multi-adapter support is not enabled for the
// account; IsEndpointNotFound tells that case apart.
func (c *Client) GetEnvironmentProfileBindings(projectID int, environmentID int) (*EnvironmentProfileBindings, error) {
	req, err := http.NewRequest(http.MethodGet, c.environmentProfileBindingsURL(projectID, environmentID), nil)
	if err != nil {
		return nil, err
	}
	return c.sendEnvironmentProfileBindingsRequest(req)
}

// UpdateEnvironmentProfileBindings replaces the connection profiles bound to a deployment
// environment. Exactly one binding must have the `default` tag, and at most one more may
// be given.
func (c *Client) UpdateEnvironmentProfileBindings(
	projectID int,
	environmentID int,
	bindings []ProfileBinding,
) (*EnvironmentProfileBindings, error) {
	if bindings == nil {
		// a nil slice would be sent as null
		bindings = []ProfileBinding{}
	}
	payload, err := json.Marshal(environmentProfileBindingsRequest{Bindings: bindings})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequest(
		http.MethodPut,
		c.environmentProfileBindingsURL(projectID, environmentID),
		bytes.NewReader(payload),
	)
	if err != nil {
		return nil, err
	}
	return c.sendEnvironmentProfileBindingsRequest(req)
}

func (c *Client) sendEnvironmentProfileBindingsRequest(req *http.Request) (*EnvironmentProfileBindings, error) {
	body, err := c.doRequestWithRetry(req)
	if err != nil {
		return nil, err
	}

	response := environmentProfileBindingsResponse{}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, err
	}
	return &response.Data, nil
}

// IsEndpointNotFound reports whether err is an HTTP 404, whatever its body. Unlike
// IsResourceNotFound, it does not claim that a resource was deleted: an endpoint behind a
// feature that is not enabled answers 404 too.
func IsEndpointNotFound(err error) bool {
	if err == nil {
		return false
	}

	var responseErr *ResponseError
	if errors.As(err, &responseErr) {
		return responseErr.StatusCode == http.StatusNotFound
	}
	// A 404 whose body does not itself say 404 is reported as a plain error.
	return strings.HasPrefix(err.Error(), "unexpected status code 404")
}
