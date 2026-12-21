package validators

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// UseUnknownWhenProfileChanges is a plan modifier that sets a field to unknown
// when the environment's primary profile is being newly set or changed, through
// primary_profile_id or through the `default` binding of connection_profiles.
// When the profile is stable (config matches state), the existing state value is
// preserved so the plan can settle. This prevents both "inconsistent result after
// apply" errors and perpetual diffs for connection_id, credential_id, and
// extended_attributes_id, which the API mirrors from the profile onto the environment.
// A change to the additional binding of connection_profiles alone leaves them as they are.
type UseUnknownWhenProfileChanges struct{}

func (m UseUnknownWhenProfileChanges) Description(_ context.Context) string {
	return "Sets the value to unknown when the primary profile is newly set or changed, since the API will determine the value from the profile."
}

func (m UseUnknownWhenProfileChanges) MarkdownDescription(_ context.Context) string {
	return "Sets the value to unknown when the primary profile (`primary_profile_id`, or the `default` profile of `connection_profiles`) is newly set or changed, since the API will determine the value from the profile."
}

func (m UseUnknownWhenProfileChanges) PlanModifyInt64(ctx context.Context, req planmodifier.Int64Request, resp *planmodifier.Int64Response) {
	configProfileID := effectiveDefaultProfile(ctx, req.Config)

	// If the config sets no profile, do nothing
	if configProfileID.IsNull() {
		return
	}

	// If the config profile is known and matches state, the profile hasn't
	// changed — preserve the existing state value so the plan settles.
	stateProfileID := effectiveDefaultProfile(ctx, req.State)

	if !configProfileID.IsUnknown() && configProfileID.Equal(stateProfileID) {
		resp.PlanValue = req.StateValue
		return
	}

	// Otherwise the profile is new, changing, or unknown (referencing an
	// un-created resource) — let the API determine this field's value.
	resp.PlanValue = types.Int64Unknown()
}
