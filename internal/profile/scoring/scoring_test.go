// SPDX-License-Identifier: Apache-2.0

package scoring

import (
	"errors"
	"testing"
	"time"
)

func TestBatteryWinsRawCapacityButNotDeployment(t *testing.T) {
	now := time.Now()
	readings := []Reading{
		{Dimension: "working_memory", Axis: Capacity, Provenance: Battery, Value: 0.99, RecordedAt: now},
		{Dimension: "working_memory", Axis: Capacity, Provenance: SelfReport, Value: 0.4, RecordedAt: now.Add(time.Hour)},
		{Dimension: "working_memory", Axis: Deployment, Provenance: Battery, Value: 0.95, RecordedAt: now},
		{Dimension: "working_memory", Axis: Deployment, Provenance: Passive, Value: 0.25, RecordedAt: now},
	}
	capacity, err := Effective(readings, Capacity, RawCapacity)
	if err != nil || capacity.Provenance != Battery {
		t.Fatalf("capacity=%+v err=%v", capacity, err)
	}
	deployment, err := Effective(readings, Deployment, Executive)
	if err != nil || deployment.Provenance != Passive {
		t.Fatalf("deployment=%+v err=%v", deployment, err)
	}
}

func TestOverrideAndClinicalPrecedence(t *testing.T) {
	now := time.Now()
	readings := []Reading{
		{Axis: Deployment, Provenance: Passive, Value: 0.2, RecordedAt: now},
		{Axis: Deployment, Provenance: Clinical, Value: 0.3, RecordedAt: now},
		{Axis: Deployment, Provenance: Override, Value: 0.4, RecordedAt: now.Add(-time.Hour)},
	}
	got, err := Effective(readings, Deployment, Executive)
	if err != nil || got.Provenance != Override {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestNewestBreaksEqualPrecedenceTie(t *testing.T) {
	now := time.Now()
	readings := []Reading{{Axis: Deployment, Provenance: SelfReport, Value: 1, RecordedAt: now}, {Axis: Deployment, Provenance: Passive, Value: 2, RecordedAt: now.Add(time.Minute)}}
	got, _ := Effective(readings, Deployment, Executive)
	if got.Value != 2 {
		t.Fatalf("got=%+v", got)
	}
}

func TestNoApplicableReading(t *testing.T) {
	_, err := Effective([]Reading{{Axis: Capacity}}, Deployment, Executive)
	if !errors.Is(err, ErrNoReading) {
		t.Fatalf("err=%v", err)
	}
}
