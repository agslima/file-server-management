package uploadrecovery

import (
	"testing"
	"time"
)

func TestPolicyDeadline(t *testing.T) {
	base := time.Date(2026, 1, 1, 23, 59, 59, 999999000, time.UTC)
	offset := time.FixedZone("offset", 5*3600+1800)
	for _, tc := range []struct {
		name        string
		input, want time.Time
	}{
		{"exact microsecond", base, base},
		{"one nanosecond over", base.Add(time.Nanosecond), base.Add(time.Microsecond)},
		{"day rollover", base.Add(999 * time.Nanosecond), base.Add(time.Microsecond)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := policyDeadline(tc.input.In(offset))
			if got.Location() != time.UTC || !got.Equal(tc.want) {
				t.Fatalf("deadline = %v, want %v in UTC", got, tc.want)
			}
			if policyDeadline(got) != got {
				t.Fatal("normalizing a stored deadline changed it")
			}
		})
	}
}
