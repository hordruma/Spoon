// SPDX-License-Identifier: Apache-2.0

// Package workload estimates coordination load and selects transparent support.
// It deliberately keeps task difficulty separate from executive scaffolding.
package workload

import (
	"fmt"
	"sort"
)

type Tier string

const (
	Observe   Tier = "observe"
	Anchor    Tier = "anchor"
	Structure Tier = "structure"
	Protect   Tier = "protect"
)

type Signals struct {
	ActiveProjects   int
	RunningAgents    int
	BlockedDecisions int
	ContextSwitches  int
	RiskyActions     int
	// The four *Support fields are support-NEED in [0,1] (0 = none, 1 = maximal),
	// the same polarity as adapt.Support. Presence-based: a maximal-impairment
	// reading (need 1.0) is a real datum, not "no data". This is deliberately not
	// spared-ness — an earlier version treated these as spared-ness with a `>0`
	// guard, which gave the most-impaired user (need 1.0 from a 0.0 reading) no
	// support at all.
	AttentionSupport     float64
	InitiationSupport    float64
	MonitoringSupport    float64
	WorkingMemorySupport float64
	ForceProtect         bool
	MaxActiveOverride    int
}

type Assessment struct {
	Tier                  Tier     `json:"tier"`
	CoordinationLoad      int      `json:"coordinationLoad"`
	MaxActiveProjects     int      `json:"maxActiveProjects"`
	AllowNewStarts        bool     `json:"allowNewStarts"`
	KeepChallengeLevel    bool     `json:"keepChallengeLevel"`
	RequireHandoffPackets bool     `json:"requireHandoffPackets"`
	RequireVerification   bool     `json:"requireVerification"`
	Reasons               []string `json:"reasons"`
	RecommendedAction     string   `json:"recommendedAction"`
}

func Assess(s Signals) Assessment {
	score := clamp((s.ActiveProjects-1)*18, 0, 45) + clamp(s.RunningAgents-2, 0, 8)*3 +
		clamp(s.BlockedDecisions, 0, 5)*9 + clamp(s.ContextSwitches-2, 0, 10)*3 +
		clamp(s.RiskyActions, 0, 3)*7
	score += supportAdjustment(s.AttentionSupport, 6)
	score += supportAdjustment(s.InitiationSupport, 4)
	score += supportAdjustment(s.MonitoringSupport, 5)
	score += supportAdjustment(s.WorkingMemorySupport, 6)
	score = clamp(score, 0, 100)

	tier := Observe
	switch {
	case s.ForceProtect || score >= 70:
		tier = Protect
	case score >= 45:
		tier = Structure
	case score >= 25:
		tier = Anchor
	}
	maxActive := map[Tier]int{Observe: 3, Anchor: 2, Structure: 2, Protect: 1}[tier]
	if s.MaxActiveOverride > 0 {
		maxActive = s.MaxActiveOverride
	}
	reasons := reasons(s, tier)
	a := Assessment{
		Tier: tier, CoordinationLoad: score, MaxActiveProjects: maxActive,
		AllowNewStarts:     s.ActiveProjects < maxActive && tier != Protect,
		KeepChallengeLevel: true, RequireHandoffPackets: tier == Structure || tier == Protect,
		RequireVerification: s.MonitoringSupport >= verifyNeedThreshold,
		Reasons:             reasons,
	}
	switch tier {
	case Observe:
		a.RecommendedAction = "Keep the portfolio visible; no extra structure needed."
	case Anchor:
		a.RecommendedAction = "Keep the current project and next action persistent."
	case Structure:
		a.RecommendedAction = "Sequence user decisions; let autonomous lanes continue in the background."
	case Protect:
		a.RecommendedAction = "Protect one foreground project and defer new starts until a handoff."
	}
	return a
}

func reasons(s Signals, tier Tier) []string {
	var out []string
	if s.ActiveProjects > 1 {
		out = append(out, fmt.Sprintf("%d projects are active", s.ActiveProjects))
	}
	if s.ContextSwitches > 3 {
		out = append(out, fmt.Sprintf("%d recent context switches", s.ContextSwitches))
	}
	if s.BlockedDecisions > 0 {
		out = append(out, fmt.Sprintf("%d decisions need you", s.BlockedDecisions))
	}
	if s.RunningAgents > 4 {
		out = append(out, fmt.Sprintf("%d agents are running", s.RunningAgents))
	}
	if s.RiskyActions > 0 {
		out = append(out, "risky actions need deliberate review")
	}
	if s.AttentionSupport >= reasonNeedThreshold {
		out = append(out, "attention support is enabled from your profile")
	}
	if s.InitiationSupport >= reasonNeedThreshold {
		out = append(out, "next-action anchoring is enabled from your profile")
	}
	if s.WorkingMemorySupport >= reasonNeedThreshold {
		out = append(out, "context memory support is enabled from your profile")
	}
	if s.ForceProtect {
		out = append(out, "you turned on protect focus")
	}
	if len(out) == 0 {
		out = append(out, "coordination demand is currently light")
	}
	sort.Strings(out)
	return out
}

// Need thresholds. Support scaffolding engages above half a unit of need, and a
// profile-driven reason is surfaced when need is clearly present.
const (
	supportNeedFloor    = .5
	verifyNeedThreshold = .55
	reasonNeedThreshold = .6
)

// supportAdjustment contributes to the coordination-load score in proportion to
// support need above the floor: need 0.5 → 0, need 1.0 → max. A maximal-
// impairment need of 1.0 now contributes the full weight (it previously
// contributed nothing, the polarity bug this fix closes).
func supportAdjustment(need float64, max int) int {
	if need <= supportNeedFloor {
		return 0
	}
	if need > 1 {
		need = 1
	}
	return int((need - supportNeedFloor) * 2 * float64(max))
}

func clamp(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}
