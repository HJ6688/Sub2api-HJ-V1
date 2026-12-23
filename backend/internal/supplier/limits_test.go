package supplier

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/stretchr/testify/require"
)

func TestSupplierPersonalLimits(t *testing.T) {
	site := ContributionLimits{"day_amount": "1.00000001", "month_requests": "100"}
	for _, v := range []ContributionLimits{
		{"day_amount": "1.00000002"}, {"month_requests": "101"}, {"day_tokens": "1.5"},
		{"month_tokens": "-1"}, {"month_amount": "0.000000001"}, {"other": "42"},
	} {
		_, err := v.encode(site)
		require.ErrorIs(t, err, ErrInvalid)
	}
	out, err := (ContributionLimits{"day_amount": "1.00000001", "month_requests": "0", "day_tokens": "9999"}).encode(site)
	require.NoError(t, err)
	require.JSONEq(t, `{"day_amount":"1.00000001","day_tokens":"9999"}`, out)
	loc := timezone.Location()
	day, month := periodEnds(time.Date(2028, time.February, 28, 23, 59, 59, 0, loc))
	require.Equal(t, time.Date(2028, time.February, 29, 0, 0, 0, 0, loc), day)
	require.Equal(t, time.Date(2028, time.March, 1, 0, 0, 0, 0, loc), month)
}
