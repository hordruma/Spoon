// SPDX-License-Identifier: Apache-2.0
package desk

import (
	"strings"

	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
	"github.com/hordruma/spoon/internal/workload"
)

type Presentation struct {
	Mode                  string `json:"mode"`
	Density               string `json:"density"`
	VisibleLanes          int    `json:"visibleLanes"`
	PersistentAnchor      bool   `json:"persistentAnchor"`
	EmphasizeVerification bool   `json:"emphasizeVerification"`
	SingleLane            bool   `json:"singleLane"`
	Reason                string `json:"reason"`
}

type PresentationPreferences struct {
	WorkspaceMode string
	VisibleLanes  int
}

func presentation(readings []store.StoredReading, override string) Presentation {
	p := Presentation{Mode: "overview", Density: "comfortable", VisibleLanes: 3, Reason: "Balanced overview"}
	values := map[string]float64{}
	for _, r := range readings {
		if r.Axis == scoring.Deployment {
			values[r.Dimension] = r.Value
		}
	}
	var reasons []string
	if v, ok := values["attention"]; ok && v < .4 {
		p.Density = "quiet"
		reasons = append(reasons, "Nonessential activity is quiet")
	}
	contextAnchor := false
	if v, ok := values["initiation"]; ok && v < .45 {
		contextAnchor = true
	}
	if v, ok := values["working_memory"]; ok && v < .4 {
		contextAnchor = true
		p.Density = "quiet"
	}
	if contextAnchor {
		p.PersistentAnchor = true
		if p.Mode == "overview" {
			p.Mode = "anchor"
		}
		reasons = append(reasons, "Context and next action stay visible")
	}
	if v, ok := values["task_monitoring"]; ok && v < .4 {
		if p.Mode == "overview" {
			p.Mode = "verify"
		}
		p.EmphasizeVerification = true
		reasons = append(reasons, "Verification checkpoints are prominent")
	}
	if len(reasons) > 0 {
		p.Reason = strings.Join(reasons, "; ")
	}
	if override != "" && override != "adaptive" {
		p.Mode = override
		p.Reason = "Manual presentation override"
		p.SingleLane = override == "focus"
		p.VisibleLanes = map[string]int{"focus": 1, "split": 2, "overview": 3}[override]
		p.EmphasizeVerification = override == "verify"
		p.PersistentAnchor = override == "anchor"
	}
	return p
}

// AdaptivePresentationWithPreferences applies both the person's deployment
// readings and the current portfolio tier while keeping workspace shape under
// the person's control. Cognitive readings add support inside that shape; they
// do not infer that a person should see fewer lanes.
func AdaptivePresentationWithPreferences(readings []store.StoredReading, override string, tier workload.Tier, prefs PresentationPreferences) Presentation {
	view := presentation(readings, override)
	mode := prefs.WorkspaceMode
	if mode == "" {
		mode = "adaptive"
	}
	if override != "" && override != "adaptive" {
		mode = override
	}
	if mode != "adaptive" {
		view.Mode = mode
		view.VisibleLanes = map[string]int{"focus": 1, "split": 2, "overview": 3}[mode]
	}
	if prefs.VisibleLanes > 0 {
		view.VisibleLanes = prefs.VisibleLanes
	}
	if mode == "adaptive" && tier == workload.Protect {
		view.Mode, view.VisibleLanes = "focus", 1
	}
	view.SingleLane = view.VisibleLanes == 1
	if tier == workload.Protect {
		view.PersistentAnchor = true
		view.Density = "quiet"
		if mode == "adaptive" {
			view.Reason = "Portfolio load activated protected focus; " + view.Reason
		} else {
			view.Reason = "Portfolio load increased support inside your " + mode + " workspace; " + view.Reason
		}
	}
	return view
}
