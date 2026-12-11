// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"github.com/hordruma/spoon/internal/adapt"
	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
)

type dimValue struct {
	Dimension  string             `json:"dimension"`
	Value      float64            `json:"value"`
	Provenance scoring.Provenance `json:"provenance"`
}

type statsView struct {
	Capacity       []dimValue            `json:"capacity"`
	Deployment     []dimValue            `json:"deployment"`
	MeanCapacity   float64               `json:"meanCapacity"`
	MeanDeployment float64               `json:"meanDeployment"`
	Dissociation   float64               `json:"dissociation"`
	Support        adapt.Support         `json:"support"`
	Adapters       []adapt.ActiveSummary `json:"adapters"`
	Activity       activityView          `json:"activity"`
}

// activityView aggregates recorded adaptation telemetry: how often each adapter
// fired and how runs resolved. It is descriptive, not causal — a first "is this
// helping?" signal, not a claim of effect.
type activityView struct {
	Sessions      int            `json:"sessions"`
	Interventions map[string]int `json:"interventions"`
	Outcomes      map[string]int `json:"outcomes"`
	// Adaptation tension: an impulsivity cooldown followed by proceeding through
	// the gate is an Override (the friction did not change the decision); followed
	// by a decline is Honored (the pause preceded a stop). A persistently high
	// override rate is a signal the cooldown may be unwanted friction.
	Overrides int `json:"overrides"`
	Honored   int `json:"honored"`
}

func newStatsCmd() *cobra.Command {
	var dbPath string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "stats <profileID>",
		Short: "Summarize a profile: capacity vs deployment, and the active adapters",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := openProfileStore(cmd, dbPath)
			if err != nil {
				return err
			}
			defer s.Close()
			readings, err := storeReadings(cmd.Context(), s, args[0])
			if err != nil {
				return err
			}
			interventions, err := s.Interventions(cmd.Context(), args[0], 0)
			if err != nil {
				return err
			}
			view := buildStats(readings)
			view.Activity = aggregateActivity(interventions)
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(view)
			}
			return renderStats(cmd, view)
		},
	}
	cmd.Flags().StringVar(&dbPath, "db", "", "encrypted profile database path")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit the profile summary as JSON")
	return cmd
}

// buildStats selects the authoritative reading per (axis, dimension) and folds
// them into a capacity-vs-deployment summary plus the active adapters.
func buildStats(readings []scoring.Reading) statsView {
	byKey := map[string][]scoring.Reading{}
	for _, r := range readings {
		byKey[string(r.Axis)+"/"+r.Dimension] = append(byKey[string(r.Axis)+"/"+r.Dimension], r)
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var view statsView
	var capSum, depSum float64
	for _, k := range keys {
		group := byKey[k]
		axis := group[0].Axis
		kind := scoring.Executive
		if axis == scoring.Capacity {
			kind = scoring.RawCapacity
		}
		eff, err := scoring.Effective(group, axis, kind)
		if err != nil {
			continue
		}
		dv := dimValue{Dimension: eff.Dimension, Value: eff.Value, Provenance: eff.Provenance}
		if axis == scoring.Capacity {
			view.Capacity = append(view.Capacity, dv)
			capSum += eff.Value
		} else {
			view.Deployment = append(view.Deployment, dv)
			depSum += eff.Value
		}
	}
	if n := len(view.Capacity); n > 0 {
		view.MeanCapacity = capSum / float64(n)
	}
	if n := len(view.Deployment); n > 0 {
		view.MeanDeployment = depSum / float64(n)
	}
	view.Dissociation = view.MeanCapacity - view.MeanDeployment
	view.Support = adapt.FromReadings(readings)
	view.Adapters = view.Support.Summary()
	return view
}

// aggregateActivity folds telemetry rows into per-adapter fire counts and
// per-outcome counts across the recorded sessions.
func aggregateActivity(items []store.Intervention) activityView {
	v := activityView{Interventions: map[string]int{}, Outcomes: map[string]int{}}
	sessions := map[string]bool{}
	for _, it := range items {
		sessions[it.SessionID] = true
		switch it.Kind {
		case store.InterventionKind:
			v.Interventions[it.Label]++
		case store.OutcomeKind:
			v.Outcomes[it.Label]++
		}
	}
	v.Sessions = len(sessions)

	// Pair each impulsivity cooldown with the next gate decision in its session
	// to classify override vs honored. Order within a session by insertion id.
	bySession := map[string][]store.Intervention{}
	for _, it := range items {
		bySession[it.SessionID] = append(bySession[it.SessionID], it)
	}
	for _, seq := range bySession {
		sort.Slice(seq, func(i, j int) bool { return seq[i].ID < seq[j].ID })
		awaiting := false
		for _, it := range seq {
			if it.Kind == store.InterventionKind && it.Label == "impulsivity-guard" {
				awaiting = true
				continue
			}
			if it.Kind == store.OutcomeKind && awaiting {
				switch it.Label {
				case "approved":
					v.Overrides++
					awaiting = false
				case "declined":
					v.Honored++
					awaiting = false
				}
			}
		}
	}
	return v
}

func renderStats(cmd *cobra.Command, v statsView) error {
	out := cmd.OutOrStdout()
	p := func(format string, a ...any) error { _, err := fmt.Fprintf(out, format, a...); return err }

	if err := p("CAPACITY (machinery — Spoon stays out of the way)\n"); err != nil {
		return err
	}
	for _, d := range v.Capacity {
		if err := p("  %-26s %.2f\n", d.Dimension, d.Value); err != nil {
			return err
		}
	}
	if err := p("\nDEPLOYMENT (real-world execution — Spoon scaffolds)\n"); err != nil {
		return err
	}
	for _, d := range v.Deployment {
		if err := p("  %-26s %.2f\n", d.Dimension, d.Value); err != nil {
			return err
		}
	}
	if err := p("\nmean capacity %.2f · mean deployment %.2f · dissociation %+.2f\n",
		v.MeanCapacity, v.MeanDeployment, v.Dissociation); err != nil {
		return err
	}
	if err := p("\nACTIVE ADAPTERS\n"); err != nil {
		return err
	}
	if len(v.Adapters) == 0 {
		return p("  none — this profile is spared enough that Spoon stays out of the way.\n")
	}
	for _, a := range v.Adapters {
		if err := p("  %-18s need %.2f  — %s\n", a.Adapter, a.Need, a.Effect); err != nil {
			return err
		}
	}
	if v.Activity.Sessions > 0 {
		if err := p("\nRECENT ADAPTATION ACTIVITY (%d session(s))\n", v.Activity.Sessions); err != nil {
			return err
		}
		if err := p("  interventions:"); err != nil {
			return err
		}
		if err := printCounts(out, v.Activity.Interventions); err != nil {
			return err
		}
		if err := p("  outcomes:     "); err != nil {
			return err
		}
		if err := printCounts(out, v.Activity.Outcomes); err != nil {
			return err
		}
		if v.Activity.Overrides+v.Activity.Honored > 0 {
			if err := p("  cooldown tension: %d overridden (proceeded), %d honored (stopped)\n",
				v.Activity.Overrides, v.Activity.Honored); err != nil {
				return err
			}
		}
	}
	return nil
}

// printCounts writes a sorted "key=n key=n" line (or " none").
func printCounts(out interface{ Write([]byte) (int, error) }, counts map[string]int) error {
	if len(counts) == 0 {
		_, err := fmt.Fprintln(out, " none")
		return err
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, err := fmt.Fprintf(out, " %s=%d", k, counts[k]); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(out)
	return err
}
