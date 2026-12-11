// SPDX-License-Identifier: Apache-2.0

// Package orchestrator schedules user attention and autonomous swarm work.
package orchestrator

import (
	"sort"

	"github.com/hordruma/spoon/internal/workload"
)

type WorkItem struct {
	ID, ProjectID, Title, Status string
	Priority                     int
	NeedsUser, Autonomous        bool
	Dependencies                 []string
}

type Handoff struct {
	ProjectID, WorkItemID, ResumeWith string
}

type Schedule struct {
	Foreground []WorkItem `json:"foreground"`
	Autonomous []WorkItem `json:"autonomous"`
	Deferred   []WorkItem `json:"deferred"`
	// Blocked holds not-yet-done items whose dependencies are unmet (including
	// items caught in a dependency cycle or naming a nonexistent dependency).
	// They are surfaced here rather than dropped so the portfolio stays visible
	// and a stuck chain is diagnosable instead of silently absent.
	Blocked  []WorkItem `json:"blocked"`
	Handoffs []Handoff  `json:"handoffs"`
}

// Plan protects scarce user attention while keeping safe autonomous work moving.
func Plan(items []WorkItem, currentProject string, a workload.Assessment) Schedule {
	ready, blocked := partitionByReadiness(items)
	sort.SliceStable(ready, func(i, j int) bool {
		if ready[i].ProjectID == currentProject && ready[j].ProjectID != currentProject {
			return true
		}
		if ready[j].ProjectID == currentProject && ready[i].ProjectID != currentProject {
			return false
		}
		return ready[i].Priority > ready[j].Priority
	})
	projects := map[string]bool{}
	var out Schedule
	for _, item := range ready {
		if item.Autonomous && !item.NeedsUser {
			out.Autonomous = append(out.Autonomous, item)
			continue
		}
		if !projects[item.ProjectID] && len(projects) >= a.MaxActiveProjects {
			out.Deferred = append(out.Deferred, item)
			out.Handoffs = append(out.Handoffs, Handoff{item.ProjectID, item.ID, item.Title})
			continue
		}
		projects[item.ProjectID] = true
		out.Foreground = append(out.Foreground, item)
	}
	out.Blocked = blocked
	return out
}

// partitionByReadiness splits not-done items into those whose dependencies are
// all satisfied (ready) and those with at least one unmet dependency (blocked).
// A dependency on a nonexistent or not-done item — including a cycle — lands the
// item in blocked rather than dropping it from the schedule entirely.
func partitionByReadiness(items []WorkItem) (ready, blocked []WorkItem) {
	done := map[string]bool{}
	for _, item := range items {
		if item.Status == "done" {
			done[item.ID] = true
		}
	}
	for _, item := range items {
		if item.Status == "done" {
			continue
		}
		isReady := true
		for _, dependency := range item.Dependencies {
			if !done[dependency] {
				isReady = false
				break
			}
		}
		if isReady {
			ready = append(ready, item)
		} else {
			blocked = append(blocked, item)
		}
	}
	return ready, blocked
}
