package helper

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/defaults"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func EmptySetDefault(elemType attr.Type) defaults.Set {
	return setdefault.StaticValue(
		types.SetValueMust(
			elemType,
			[]attr.Value{},
		),
	)
}

// ResolveWriteOnlyString returns the write-only value if set, otherwise falls
// back to the regular attribute value. Use this to resolve _wo / non-_wo pairs
// in resource Create and Update methods.
//
// Things to know when using write-only (_wo) attributes:
//   - Write-only values are null in the plan and in the state, they only exist in
//     the config. Pass the value read from req.Config as writeOnlyValue, reading it
//     from req.Plan silently resolves to an empty string.
//   - Terraform never stores the value, so changes are detected with a companion
//     _wo_version attribute. Compare the versions between state and plan to decide
//     whether the secret has to be sent again, not the _wo value.
//   - Set the state from the plan and not from the API response, which does not
//     contain secrets. Keep the _wo attribute null and carry the version over.
//   - Validators on these attributes must use relative paths, as the schemas can be
//     nested (see PreferWriteOnlyAttributeValidator).
//
// More details in .agents/skills/write-only-attributes/SKILL.md.
func ResolveWriteOnlyString(writeOnlyValue, regularValue types.String) string {
	if !writeOnlyValue.IsNull() {
		return writeOnlyValue.ValueString()
	}
	return regularValue.ValueString()
}

func IntPointerToInt64Pointer(value *int) *int64 {
	if value == nil {
		return nil
	}
	ret := int64(*value)
	return &ret
}

func Int64ToIntPointer(value int64) *int {
	if value == 0 {
		return nil
	}
	ret := int(value)
	return &ret
}

// API data types to TF types
func SetIntToInt64OrNull(value int) types.Int64 {
	if value == 0 {
		return types.Int64Null()
	}
	return types.Int64Value(int64(value))
}

func SliceStringToSliceTypesString(input []string) []types.String {
	result := make([]types.String, len(input))
	for i, v := range input {
		result[i] = types.StringValue(v)
	}
	return result
}

func SliceIntToSliceTypesInt64(input []int) []types.Int64 {
	result := make([]types.Int64, len(input))
	for i, v := range input {
		result[i] = types.Int64Value(int64(v))
	}
	return result
}

// TF types to API data types
func Int64SetToIntSlice(set types.Set) []int {
	elements := set.Elements()
	result := make([]int, len(elements))
	for i, el := range elements {
		result[i] = int(el.(types.Int64).ValueInt64())
	}
	return result
}

func StringSetToStringSlice(set types.Set) []string {
	elements := set.Elements()
	result := make([]string, len(elements))
	for i, el := range elements {
		result[i] = el.(types.String).ValueString()
	}
	return result
}

func TypesInt64ToInt64Pointer(value types.Int64) *int64 {
	if value.IsNull() {
		return nil
	}
	fieldVal := value.ValueInt64()
	return &fieldVal
}

func TypesStringSliceToStringSlice(list []types.String) []string {
	result := make([]string, len(list))
	for i, v := range list {
		result[i] = v.ValueString()
	}
	return result
}

// useful for docs
func DocString(inp string) string {
	newString := strings.ReplaceAll(inp, "~~~", "`")
	return regexp.MustCompile(`(?m)^\t+`).ReplaceAllString(newString, "")
}

// returns trueVal, if condition == true, else falseVal
func TernaryOperator[T any](condition bool, trueVal T, falseVal T) T {
	if condition {
		return trueVal
	}
	return falseVal
}

func SliceStringToTypesListInt64Value(slice []string) (types.List, diag.Diagnostics) {
	if len(slice) == 0 {
		return types.ListNull(types.Int64Type), diag.Diagnostics{}
	}
	attrValues := make([]attr.Value, len(slice))
	for i, v := range slice {
		val, _ := strconv.Atoi(v)
		attrValues[i] = types.Int64Value(int64(val))
	}
	return types.ListValue(types.Int64Type, attrValues)
}

func TypesListInt64SliceToInt64Slice(list types.List) []int64 {
	elements := list.Elements()
	result := make([]int64, len(elements))
	for i, v := range elements {
		result[i] = v.(types.Int64).ValueInt64()
	}
	return result
}

func TypesListStringToStringSlice(list types.List) []string {
	elements := list.Elements()
	result := make([]string, len(elements))
	for i, v := range elements {
		result[i] = v.(types.String).ValueString()
	}
	return result
}

func SliceStringToTypesListStringValue(slice []string) (types.List, diag.Diagnostics) {
	attrValues := make([]attr.Value, len(slice))
	for i, v := range slice {
		attrValues[i] = types.StringValue(v)
	}
	return types.ListValue(types.StringType, attrValues)
}

func SliceStringToSliceInt64(slice []string) []int64 {
	result := make([]int64, len(slice))
	for i, v := range slice {
		result[i], _ = strconv.ParseInt(v, 10, 64)
	}
	return result
}

func NormalizeJSONString(jsonString string) string {
	jsonString = strings.ReplaceAll(jsonString, " ", "")
	jsonString = strings.ReplaceAll(jsonString, "\r", "")
	jsonString = strings.ReplaceAll(jsonString, "\n", "")
	jsonString = strings.ReplaceAll(jsonString, "\t", "")
	return jsonString
}

func ConvertStringPointer(s *string) types.String {
	if s != nil {
		return types.StringValue(*s)
	}
	return types.StringNull()
}

// HandleResourceNotFound checks if err means that the resource no longer exists.
// If so, it adds a warning diagnostic, removes the resource from state, and returns true.
// The caller should return immediately when this returns true.
// resourceName is used in the warning message, e.g. "project", "webhook".
//
// It returns false for errors that only mean the resource could not be seen
// (a 404 that did not come from the API, a bad request).
// Removing the resource in those cases would make the next plan create a
// duplicate, so the caller has to report them as errors.
func HandleResourceNotFound(ctx context.Context, err error, diagnostics *diag.Diagnostics, state *tfsdk.State, resourceName string) bool {
	if dbt_cloud.IsResourceNotFound(err) {
		diagnostics.AddWarning(
			"Resource not found",
			fmt.Sprintf("The %s was not found and has been removed from the state.", resourceName),
		)
		state.RemoveResource(ctx)
		return true
	}
	return false
}
