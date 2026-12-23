package supplier

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSupplierModelCostValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*ModelCostRule)
	}{
		{"negative version", func(r *ModelCostRule) { r.ID = -1 }},
		{"unversioned reset", func(r *ModelCostRule) { r.Mode = "default" }},
		{"unknown platform", func(r *ModelCostRule) { r.Platform = "other" }},
		{"blank model", func(r *ModelCostRule) { r.Model = "   " }},
		{"long model", func(r *ModelCostRule) { r.Model = strings.Repeat("a", 256) }},
		{"wildcard", func(r *ModelCostRule) { r.Model = "example-*" }},
		{"control", func(r *ModelCostRule) { r.Model = "ex\nample" }},
		{"bad mode", func(r *ModelCostRule) { r.Mode = "override" }},
		{"bad mixed policy", func(r *ModelCostRule) { r.ImagePolicy = "unpriced" }},
		{"bad method", func(r *ModelCostRule) { r.Method = "" }},
		{"negative", func(r *ModelCostRule) { r.ImageEach = "-1" }},
		{"over precision", func(r *ModelCostRule) { r.OutputPerMillion = "0.000000001" }},
		{"missing rate", func(r *ModelCostRule) { r.InputPerMillion = "" }},
		{"exponent", func(r *ModelCostRule) { r.CacheReadPerMillion = "1e3" }},
		{"over percent", func(r *ModelCostRule) { r.Method = "percent"; r.Value = "100.00000001" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := ModelCostRule{Platform: "openai", Model: "example", Mode: "operating", Method: "usage", InputPerMillion: "0", OutputPerMillion: "0", ImageEach: "0"}
			tc.edit(&r)
			require.ErrorIs(t, r.normalize(), ErrInvalid)
		})
	}
	r := ModelCostRule{Platform: "gemini", Model: " model/one ", Mode: "operating", Method: "usage", InputPerMillion: "0.00000001", OutputPerMillion: "0", ImageEach: "1.25"}
	require.NoError(t, r.normalize())
	require.Equal(t, "model/one", r.Model)
	require.Equal(t, "0", r.CacheReadPerMillion)
	require.Equal(t, "0", r.CacheWritePerMillion)
	r.Mode = "gross"
	require.NoError(t, r.normalize())
	require.Empty(t, r.Method)
	require.Equal(t, "0", r.ImageEach)
}
