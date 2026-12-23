package dbt_cloud

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

type recordedRequest struct {
	Method string
	Path   string
	Body   string
}

func newProfileBindingsTestClient(t *testing.T, status int, response string) (*Client, *[]recordedRequest) {
	t.Helper()
	requests := &[]recordedRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*requests = append(*requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Body: string(body)})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(server.Close)

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("failed to parse test server URL: %v", err)
	}
	return &Client{HostURL: u, HTTPClient: server.Client(), AccountID: 1, MaxRetries: 1}, requests
}

const profileBindingsPath = "/v3/accounts/1/projects/123/environments/456/profile-bindings/"

func TestGetEnvironmentProfileBindings(t *testing.T) {
	client, requests := newProfileBindingsTestClient(t, 200, `{
		"data": {
			"connection_profile_bindings": [
				{"connection_profile_id": 55, "tag": "default"},
				{"connection_profile_id": 56, "tag": null}
			],
			"warnings": [
				{"reason": "missing_credentials", "connection_profile_id": 56}
			]
		},
		"status": {"code": 200, "is_success": true}
	}`)

	got, err := client.GetEnvironmentProfileBindings(123, 456)
	if err != nil {
		t.Fatalf("GetEnvironmentProfileBindings failed: %v", err)
	}

	want := &EnvironmentProfileBindings{
		Bindings: []ProfileBinding{
			{ConnectionProfileID: 55, Tag: "default"},
			{ConnectionProfileID: 56},
		},
		Warnings: []ProfileRunWarning{{Reason: "missing_credentials", ConnectionProfileID: 56}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if !got.Bindings[0].IsDefault() || got.Bindings[1].IsDefault() {
		t.Errorf("IsDefault is wrong for %+v", got.Bindings)
	}

	wantRequests := []recordedRequest{{Method: "GET", Path: profileBindingsPath}}
	if !reflect.DeepEqual(*requests, wantRequests) {
		t.Errorf("requests = %+v, want %+v", *requests, wantRequests)
	}
}

func TestUpdateEnvironmentProfileBindings_Body(t *testing.T) {
	testCases := []struct {
		name     string
		bindings []ProfileBinding
		wantBody string
	}{
		{
			name: "default and additional: the additional binding has no tag key",
			bindings: []ProfileBinding{
				{ConnectionProfileID: 55, Tag: ProfileBindingTagDefault},
				{ConnectionProfileID: 56},
			},
			wantBody: `{"connection_profile_bindings":[{"connection_profile_id":55,"tag":"default"},{"connection_profile_id":56}]}`,
		},
		{
			name:     "default only",
			bindings: []ProfileBinding{{ConnectionProfileID: 55, Tag: ProfileBindingTagDefault}},
			wantBody: `{"connection_profile_bindings":[{"connection_profile_id":55,"tag":"default"}]}`,
		},
		{
			name:     "no bindings are sent as an empty list, not null",
			bindings: nil,
			wantBody: `{"connection_profile_bindings":[]}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, requests := newProfileBindingsTestClient(t, 200, `{
				"data": {"connection_profile_bindings": [{"connection_profile_id": 55, "tag": "default"}], "warnings": []},
				"status": {"code": 200, "is_success": true}
			}`)

			got, err := client.UpdateEnvironmentProfileBindings(123, 456, tc.bindings)
			if err != nil {
				t.Fatalf("UpdateEnvironmentProfileBindings failed: %v", err)
			}
			if len(got.Bindings) != 1 || got.Bindings[0].ConnectionProfileID != 55 || len(got.Warnings) != 0 {
				t.Errorf("decoded %+v", got)
			}

			wantRequests := []recordedRequest{{Method: "PUT", Path: profileBindingsPath, Body: tc.wantBody}}
			if !reflect.DeepEqual(*requests, wantRequests) {
				t.Errorf("requests = %+v, want %+v", *requests, wantRequests)
			}
			if !json.Valid([]byte((*requests)[0].Body)) {
				t.Errorf("body is not valid JSON: %s", (*requests)[0].Body)
			}
		})
	}
}

func TestEnvironmentProfileBindings_Errors(t *testing.T) {
	testCases := []struct {
		name                 string
		status               int
		response             string
		wantEndpointNotFound bool
		wantInMessage        string
	}{
		{
			name:                 "feature not enabled",
			status:               404,
			response:             `{"status": {"code": 404, "is_success": false, "user_message": "Not found"}, "data": null}`,
			wantEndpointNotFound: true,
		},
		{
			name:                 "404 without an API body",
			status:               404,
			response:             `<html>not found</html>`,
			wantEndpointNotFound: true,
		},
		{
			name:                 "404 whose body does not say 404",
			status:               404,
			response:             `{"detail": "Not found."}`,
			wantEndpointNotFound: true,
		},
		{
			name:          "invalid bindings",
			status:        400,
			response:      `{"status": {"code": 400, "is_success": false, "user_message": "Exactly one connection profile binding must have the default tag"}, "data": {"connection_profile_bindings": "Exactly one connection profile binding must have the default tag"}}`,
			wantInMessage: "Exactly one connection profile binding must have the default tag",
		},
		{
			name:          "forbidden",
			status:        403,
			response:      `{"status": {"code": 403, "user_message": "You do not have permission to change this environment's profiles"}}`,
			wantInMessage: "You do not have permission to change this environment's profiles",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newProfileBindingsTestClient(t, tc.status, tc.response)

			_, getErr := client.GetEnvironmentProfileBindings(123, 456)
			_, putErr := client.UpdateEnvironmentProfileBindings(123, 456, []ProfileBinding{{ConnectionProfileID: 55, Tag: "default"}})

			for method, err := range map[string]error{"GET": getErr, "PUT": putErr} {
				if err == nil {
					t.Fatalf("%s succeeded on HTTP %d", method, tc.status)
				}
				if got := IsEndpointNotFound(err); got != tc.wantEndpointNotFound {
					t.Errorf("%s: IsEndpointNotFound = %t, want %t (error: %v)", method, got, tc.wantEndpointNotFound, err)
				}
				if !strings.Contains(err.Error(), tc.wantInMessage) {
					t.Errorf("%s: error %q does not contain %q", method, err, tc.wantInMessage)
				}
			}
		})
	}

	if IsEndpointNotFound(nil) {
		t.Errorf("IsEndpointNotFound(nil) = true")
	}
}
