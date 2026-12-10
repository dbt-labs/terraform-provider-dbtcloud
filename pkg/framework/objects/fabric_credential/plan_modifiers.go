package fabric_credential

import (
	"context"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// inferAuthenticationModifier predicts `authentication` at plan time when it is not configured:
// `ServicePrincipal` without a `user` and `ActiveDirectoryPassword` with one. Without it, the
// computed value is carried over from the state, so removing an explicit `external_oauth` from
// the config would plan no change and never fall back to the inferred value.
type inferAuthenticationModifier struct{}

func (m inferAuthenticationModifier) Description(ctx context.Context) string {
	return "When not set, is inferred from `user`: ServicePrincipal without a user, ActiveDirectoryPassword with one."
}

func (m inferAuthenticationModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m inferAuthenticationModifier) PlanModifyString(
	ctx context.Context,
	req planmodifier.StringRequest,
	resp *planmodifier.StringResponse,
) {
	// the resource is being destroyed
	if req.Plan.Raw.IsNull() {
		return
	}

	// an explicit value is always kept as is
	if !req.ConfigValue.IsNull() {
		return
	}

	var user types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("user"), &user)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// the user is not known yet, so neither is the inferred authentication
	if user.IsUnknown() {
		resp.PlanValue = types.StringUnknown()
		return
	}

	resp.PlanValue = types.StringValue(dbt_cloud.InferFabricAuthentication(user.ValueString()))
}
