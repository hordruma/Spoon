// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestBatterySamplesRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "bs.db"), &memoryKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, v := range []float64{250, 300, 275} {
		if err := s.AddBatterySample(ctx, BatterySample{
			ProfileID: "ref", TaskID: "simple_rt", Metric: "median_rt_ms", Value: v, RecordedAt: time.Unix(int64(i), 0),
		}); err != nil {
			t.Fatal(err)
		}
	}
	// A sample for a different metric must not bleed in.
	_ = s.AddBatterySample(ctx, BatterySample{ProfileID: "ref", TaskID: "digit_span_forward", Metric: "max_span", Value: 7})

	got, err := s.BatterySamples(ctx, "ref", "simple_rt", "median_rt_ms")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Value != 250 || got[2].Value != 275 {
		t.Fatalf("unexpected samples (want ordered 250,300,275): %+v", got)
	}
	if err := s.AddBatterySample(ctx, BatterySample{ProfileID: "ref"}); err == nil {
		t.Fatal("expected validation error for incomplete sample")
	}
}
