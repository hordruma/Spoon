// SPDX-License-Identifier: Apache-2.0

// Package scoring implements Spoon's two-axis, provenance-aware score selection.
package scoring

import (
	"errors"
	"time"
)

type Axis string

const (
	Capacity   Axis = "capacity"
	Deployment Axis = "deployment"
)

type Provenance string

const (
	Clinical   Provenance = "clinical_report"
	Override   Provenance = "manual_override"
	Passive    Provenance = "passive_telemetry"
	SelfReport Provenance = "self_report"
	Battery    Provenance = "gamified_battery"
)

// ConstructKind distinguishes raw capacities the battery can measure validly
// from executive/deployment constructs where real-world evidence outranks it.
type ConstructKind string

const (
	RawCapacity ConstructKind = "raw_capacity"
	Executive   ConstructKind = "executive"
)

type Reading struct {
	Dimension  string
	Axis       Axis
	Provenance Provenance
	Value      float64
	RecordedAt time.Time
}

var ErrNoReading = errors.New("no applicable dimension reading")

// Effective selects the authoritative reading for one axis. Manual overrides
// and clinical reports always win. Battery results win for raw capacity only;
// passive and self-report evidence win for deployment/executive constructs.
func Effective(readings []Reading, axis Axis, kind ConstructKind) (Reading, error) {
	var best Reading
	bestRank := -1
	found := false
	for _, reading := range readings {
		if reading.Axis != axis {
			continue
		}
		rank := precedence(reading.Provenance, axis, kind)
		if !found || rank > bestRank || (rank == bestRank && reading.RecordedAt.After(best.RecordedAt)) {
			best, bestRank, found = reading, rank, true
		}
	}
	if !found {
		return Reading{}, ErrNoReading
	}
	return best, nil
}

func precedence(source Provenance, axis Axis, kind ConstructKind) int {
	switch source {
	case Override:
		return 500
	case Clinical:
		return 400
	}
	if axis == Capacity && kind == RawCapacity {
		switch source {
		case Battery:
			return 300
		case Passive, SelfReport:
			return 200
		}
	}
	switch source {
	case Passive, SelfReport:
		return 300
	case Battery:
		return 100
	}
	return 0
}
