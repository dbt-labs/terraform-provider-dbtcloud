package validators_test

import (
	"context"
	"strings"
	"testing"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/framework/objects/environment/validators"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The attributes of dbtcloud_environment that the profile validators and plan modifiers read.
var profileTestSchema = schema.Schema{
	Attributes: map[string]schema.Attribute{
		"type":                   schema.StringAttribute{},
		"primary_profile_id":     schema.Int64Attribute{},
		"connection_id":          schema.Int64Attribute{},
		"credential_id":          schema.Int64Attribute{},
		"extended_attributes_id": schema.Int64Attribute{},
		"connection_profiles": schema.SetNestedAttribute{
			NestedObject: schema.NestedAttributeObject{
				Attributes: map[string]schema.Attribute{
					"profile_id": schema.Int64Attribute{},
					"tag":        schema.StringAttribute{},
				},
			},
		},
	},
}

var (
	bindingObjectType = tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"profile_id": tftypes.Number,
		"tag":        tftypes.String,
	}}
	bindingSetType    = tftypes.Set{ElementType: bindingObjectType}
	profileObjectType = tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"type":                   tftypes.String,
		"primary_profile_id":     tftypes.Number,
		"connection_id":          tftypes.Number,
		"credential_id":          tftypes.Number,
		"extended_attributes_id": tftypes.Number,
		"connection_profiles":    bindingSetType,
	}}
)

// unknown stands for a value that is not known at plan time, in the helpers below.
var unknown = tftypes.UnknownValue

// binding builds one element of connection_profiles. profileID and tag are a value, nil
// for null, or unknown.
func binding(profileID any, tag any) tftypes.Value {
	return tftypes.NewValue(bindingObjectType, map[string]tftypes.Value{
		"profile_id": tftypes.NewValue(tftypes.Number, profileID),
		"tag":        tftypes.NewValue(tftypes.String, tag),
	})
}

func bindings(elements ...tftypes.Value) tftypes.Value {
	return tftypes.NewValue(bindingSetType, elements)
}

// profileValues builds the raw value of a config or a state. Attributes that are left out are null.
func profileValues(values map[string]tftypes.Value) tftypes.Value {
	all := map[string]tftypes.Value{}
	for name, attributeType := range profileObjectType.AttributeTypes {
		all[name] = tftypes.NewValue(attributeType, nil)
	}
	for name, value := range values {
		all[name] = value
	}
	return tftypes.NewValue(profileObjectType, all)
}

func number(value any) tftypes.Value { return tftypes.NewValue(tftypes.Number, value) }
func text(value any) tftypes.Value   { return tftypes.NewValue(tftypes.String, value) }

func TestConnectionProfilesValidator(t *testing.T) {
	t.Parallel()

	deployment := text("deployment")
	valid := bindings(binding(55, "default"), binding(56, nil))

	tests := map[string]struct {
		config map[string]tftypes.Value
		// a fragment of each expected error; none when the config is valid
		wantErrors []string
	}{
		"default and additional profile": {
			config: map[string]tftypes.Value{"type": deployment, "connection_profiles": valid},
		},
		"default profile only": {
			config: map[string]tftypes.Value{"type": deployment, "connection_profiles": bindings(binding(55, "default"))},
		},
		"not set": {
			config: map[string]tftypes.Value{"type": text("development"), "connection_id": number(11)},
		},
		"whole set unknown": {
			config: map[string]tftypes.Value{"type": deployment, "connection_profiles": tftypes.NewValue(bindingSetType, unknown)},
		},
		"profile ids unknown": {
			config: map[string]tftypes.Value{
				"type":                deployment,
				"connection_profiles": bindings(binding(unknown, "default"), binding(unknown, nil)),
			},
		},
		"zero direct fields count as not set": {
			config: map[string]tftypes.Value{
				"type": deployment, "connection_profiles": valid,
				"connection_id": number(0), "credential_id": number(0), "extended_attributes_id": number(0),
			},
		},
		"unknown direct fields and primary profile are not rejected": {
			config: map[string]tftypes.Value{
				"type": deployment, "connection_profiles": valid,
				"connection_id": number(unknown), "primary_profile_id": number(unknown),
			},
		},
		"unknown environment type is not rejected": {
			config: map[string]tftypes.Value{"type": text(unknown), "connection_profiles": valid},
		},
		"with connection_id": {
			config:     map[string]tftypes.Value{"type": deployment, "connection_profiles": valid, "connection_id": number(11)},
			wantErrors: []string{"Remove connection_id and"},
		},
		"with credential_id": {
			config:     map[string]tftypes.Value{"type": deployment, "connection_profiles": valid, "credential_id": number(22)},
			wantErrors: []string{"Remove credential_id and"},
		},
		"with extended_attributes_id": {
			config:     map[string]tftypes.Value{"type": deployment, "connection_profiles": valid, "extended_attributes_id": number(33)},
			wantErrors: []string{"Remove extended_attributes_id and"},
		},
		"with all direct fields: one error that names them": {
			config: map[string]tftypes.Value{
				"type": deployment, "connection_profiles": valid,
				"connection_id": number(11), "credential_id": number(22), "extended_attributes_id": number(33),
			},
			wantErrors: []string{"Remove connection_id, credential_id, extended_attributes_id and"},
		},
		"with primary_profile_id": {
			config:     map[string]tftypes.Value{"type": deployment, "connection_profiles": valid, "primary_profile_id": number(55)},
			wantErrors: []string{"primary_profile_id and connection_profiles cannot both be set"},
		},
		"development environment": {
			config:     map[string]tftypes.Value{"type": text("development"), "connection_profiles": valid},
			wantErrors: []string{"only be set on environments of type deployment, not development"},
		},
		"three profiles": {
			config: map[string]tftypes.Value{
				"type":                deployment,
				"connection_profiles": bindings(binding(55, "default"), binding(56, nil), binding(57, nil)),
			},
			wantErrors: []string{"At most 2 connection profiles can be bound to an environment, got 3"},
		},
		"three unknown profiles are too many whatever they are": {
			config: map[string]tftypes.Value{
				"type":                deployment,
				"connection_profiles": bindings(binding(unknown, "default"), binding(unknown, nil), binding(57, nil)),
			},
			wantErrors: []string{"At most 2 connection profiles"},
		},
		"same profile twice": {
			config: map[string]tftypes.Value{
				"type":                deployment,
				"connection_profiles": bindings(binding(55, "default"), binding(55, nil)),
			},
			wantErrors: []string{"Connection profile 55 is listed more than once"},
		},
		"no default profile": {
			config: map[string]tftypes.Value{
				"type":                deployment,
				"connection_profiles": bindings(binding(55, nil), binding(56, nil)),
			},
			wantErrors: []string{`Exactly one connection profile must have tag = "default", got 0`},
		},
		"two default profiles": {
			config: map[string]tftypes.Value{
				"type":                deployment,
				"connection_profiles": bindings(binding(55, "default"), binding(56, "default")),
			},
			wantErrors: []string{`Exactly one connection profile must have tag = "default", got 2`},
		},
		"empty set": {
			config:     map[string]tftypes.Value{"type": deployment, "connection_profiles": bindings()},
			wantErrors: []string{`Exactly one connection profile must have tag = "default", got 0`},
		},
		"defaults are not counted while a tag is unknown": {
			config: map[string]tftypes.Value{
				"type":                deployment,
				"connection_profiles": bindings(binding(55, unknown), binding(56, nil)),
			},
		},
		"every broken rule is reported at once": {
			config: map[string]tftypes.Value{
				"type":                text("development"),
				"primary_profile_id":  number(55),
				"connection_id":       number(11),
				"connection_profiles": bindings(binding(55, nil), binding(56, nil), binding(57, nil)),
			},
			wantErrors: []string{
				"Remove connection_id and",
				"primary_profile_id and connection_profiles cannot both be set",
				"not development",
				"At most 2 connection profiles",
				"got 0",
			},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()

			config := tfsdk.Config{Schema: profileTestSchema, Raw: profileValues(tc.config)}
			var configValue types.Set
			if diags := config.GetAttribute(ctx, path.Root("connection_profiles"), &configValue); diags.HasError() {
				t.Fatalf("failed to read connection_profiles from the config fixture: %v", diags)
			}

			resp := &validator.SetResponse{}
			validators.ConnectionProfilesValidator{}.ValidateSet(ctx, validator.SetRequest{
				Path:        path.Root("connection_profiles"),
				ConfigValue: configValue,
				Config:      config,
			}, resp)

			errs := resp.Diagnostics.Errors()
			if len(errs) != len(tc.wantErrors) {
				t.Fatalf("got %d errors, want %d: %v", len(errs), len(tc.wantErrors), resp.Diagnostics)
			}
			for i, want := range tc.wantErrors {
				if !strings.Contains(errs[i].Detail(), want) {
					t.Errorf("error %d = %q, want it to contain %q", i, errs[i].Detail(), want)
				}
			}
		})
	}
}

// The validator must also work on a schema without the attributes it cross-checks.
func TestConnectionProfilesValidator_SchemaWithoutOtherAttributes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	onlyProfiles := schema.Schema{Attributes: map[string]schema.Attribute{
		"connection_profiles": profileTestSchema.Attributes["connection_profiles"],
	}}
	config := tfsdk.Config{
		Schema: onlyProfiles,
		Raw: tftypes.NewValue(
			tftypes.Object{AttributeTypes: map[string]tftypes.Type{"connection_profiles": bindingSetType}},
			map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"))},
		),
	}
	var configValue types.Set
	if diags := config.GetAttribute(ctx, path.Root("connection_profiles"), &configValue); diags.HasError() {
		t.Fatalf("failed to read the config fixture: %v", diags)
	}

	resp := &validator.SetResponse{}
	validators.ConnectionProfilesValidator{}.ValidateSet(ctx, validator.SetRequest{
		Path: path.Root("connection_profiles"), ConfigValue: configValue, Config: config,
	}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected errors: %v", resp.Diagnostics)
	}
}

// connection_id, credential_id and extended_attributes_id follow the primary profile of
// the environment, whichever attribute sets it.
func TestUseUnknownWhenProfileChanges_ConnectionProfiles(t *testing.T) {
	t.Parallel()

	stateValue := types.Int64Value(456)
	keepsPlan := types.Int64Value(789)

	tests := map[string]struct {
		config map[string]tftypes.Value
		// nil for an environment that does not exist yet
		state map[string]tftypes.Value
		want  types.Int64
	}{
		"new environment with connection_profiles": {
			config: map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(56, nil))},
			state:  nil,
			want:   types.Int64Unknown(),
		},
		"default profile unchanged": {
			config: map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(56, nil))},
			state:  map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(56, nil))},
			want:   stateValue,
		},
		"only the additional profile changes": {
			config: map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(57, nil))},
			state:  map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(56, nil))},
			want:   stateValue,
		},
		"the additional profile is not known yet": {
			config: map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(unknown, nil))},
			state:  map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"))},
			want:   stateValue,
		},
		"default profile switched": {
			config: map[string]tftypes.Value{"connection_profiles": bindings(binding(56, "default"), binding(55, nil))},
			state:  map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(56, nil))},
			want:   types.Int64Unknown(),
		},
		"default profile not known yet": {
			config: map[string]tftypes.Value{"connection_profiles": bindings(binding(unknown, "default"), binding(56, nil))},
			state:  map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(56, nil))},
			want:   types.Int64Unknown(),
		},
		"tags not known yet": {
			config: map[string]tftypes.Value{"connection_profiles": bindings(binding(55, unknown), binding(56, nil))},
			state:  map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(56, nil))},
			want:   types.Int64Unknown(),
		},
		"whole set not known yet": {
			config: map[string]tftypes.Value{"connection_profiles": tftypes.NewValue(bindingSetType, unknown)},
			state:  map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"))},
			want:   types.Int64Unknown(),
		},
		"primary_profile_id replaced by connection_profiles with the same profile": {
			config: map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(56, nil))},
			state:  map[string]tftypes.Value{"primary_profile_id": number(55)},
			want:   stateValue,
		},
		"primary_profile_id replaced by connection_profiles with another profile": {
			config: map[string]tftypes.Value{"connection_profiles": bindings(binding(56, "default"))},
			state:  map[string]tftypes.Value{"primary_profile_id": number(55)},
			want:   types.Int64Unknown(),
		},
		"connection_profiles replaced by primary_profile_id with the same profile": {
			config: map[string]tftypes.Value{"primary_profile_id": number(55)},
			state:  map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(56, nil))},
			want:   stateValue,
		},
		"connection_profiles replaced by primary_profile_id with another profile": {
			config: map[string]tftypes.Value{"primary_profile_id": number(57)},
			state:  map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(56, nil))},
			want:   types.Int64Unknown(),
		},
		"connection_profiles removed: the plan is left alone": {
			config: map[string]tftypes.Value{},
			state:  map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"), binding(56, nil))},
			want:   keepsPlan,
		},
		"no default profile in the config: the plan is left alone": {
			config: map[string]tftypes.Value{"connection_profiles": bindings(binding(55, nil))},
			state:  map[string]tftypes.Value{"connection_profiles": bindings(binding(55, "default"))},
			want:   keepsPlan,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			state := tfsdk.State{Schema: profileTestSchema, Raw: tftypes.NewValue(profileObjectType, nil)}
			if tc.state != nil {
				state.Raw = profileValues(tc.state)
			}
			req := planmodifier.Int64Request{
				ConfigValue: types.Int64Null(),
				PlanValue:   keepsPlan,
				StateValue:  stateValue,
				Config:      tfsdk.Config{Schema: profileTestSchema, Raw: profileValues(tc.config)},
				State:       state,
			}
			resp := &planmodifier.Int64Response{PlanValue: req.PlanValue}

			validators.UseUnknownWhenProfileChanges{}.PlanModifyInt64(context.Background(), req, resp)

			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected errors: %v", resp.Diagnostics)
			}
			if !resp.PlanValue.Equal(tc.want) {
				t.Errorf("planned value = %s, want %s", resp.PlanValue, tc.want)
			}
		})
	}
}
