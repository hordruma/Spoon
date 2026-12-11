// SPDX-License-Identifier: Apache-2.0
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type PortfolioPreferences struct {
	ProfileID             string    `json:"profileId"`
	ProtectFocus          bool      `json:"protectFocus"`
	MaxActiveProjects     int       `json:"maxActiveProjects"`
	WorkspaceMode         string    `json:"workspaceMode"`
	VisibleLanes          int       `json:"visibleLanes"`
	CurrentProjectID      string    `json:"currentProjectId"`
	AttentionAperture     string    `json:"attentionAperture"`
	MemoryAnchor          bool      `json:"memoryAnchor"`
	TimeAnchors           bool      `json:"timeAnchors"`
	FirstStepSupport      bool      `json:"firstStepSupport"`
	SwitchGuard           bool      `json:"switchGuard"`
	ReduceMotion          bool      `json:"reduceMotion"`
	LargeText             bool      `json:"largeText"`
	PlainLanguage         bool      `json:"plainLanguage"`
	CaptureShelf          bool      `json:"captureShelf"`
	QuietStatus           bool      `json:"quietStatus"`
	EmphasizeVerification bool      `json:"emphasizeVerification"`
	UpdatedAt             time.Time `json:"updatedAt"`
}

type HandoffPacket struct {
	ID, ProjectID, FromWorkItemID string
	Summary, OpenDecision         string
	ResumeAction, Status          string
	CreatedAt, UpdatedAt          time.Time
}

func (s *Store) PutPortfolioPreferences(ctx context.Context, p PortfolioPreferences) error {
	if p.ProfileID == "" {
		return fmt.Errorf("profile id is required")
	}
	if p.MaxActiveProjects < 0 || p.MaxActiveProjects > 12 {
		return fmt.Errorf("max active projects must be between 1 and 12, or 0 for adaptive")
	}
	if p.VisibleLanes < 0 || p.VisibleLanes > 6 {
		return fmt.Errorf("visible lanes must be between 1 and 6, or 0 for adaptive")
	}
	if p.WorkspaceMode == "" {
		p.WorkspaceMode = "adaptive"
	}
	switch p.WorkspaceMode {
	case "adaptive", "focus", "split", "overview":
	default:
		return fmt.Errorf("workspace mode must be adaptive, focus, split, or overview")
	}
	if p.AttentionAperture == "" {
		p.AttentionAperture = "adaptive"
	}
	switch p.AttentionAperture {
	case "adaptive", "focus", "split", "overview", "settle", "guide", "parallel", "map":
	default:
		return fmt.Errorf("attention aperture must be adaptive, focus, split, or overview")
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO portfolio_preferences(profile_id,protect_focus,max_active_projects,workspace_mode,visible_lanes,current_project_id,attention_aperture,memory_anchor,time_anchors,first_step_support,switch_guard,reduce_motion,large_text,plain_language,capture_shelf,quiet_status,emphasize_verification,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(profile_id) DO UPDATE SET protect_focus=excluded.protect_focus,max_active_projects=excluded.max_active_projects,workspace_mode=excluded.workspace_mode,visible_lanes=excluded.visible_lanes,current_project_id=excluded.current_project_id,attention_aperture=excluded.attention_aperture,memory_anchor=excluded.memory_anchor,time_anchors=excluded.time_anchors,first_step_support=excluded.first_step_support,switch_guard=excluded.switch_guard,reduce_motion=excluded.reduce_motion,large_text=excluded.large_text,plain_language=excluded.plain_language,capture_shelf=excluded.capture_shelf,quiet_status=excluded.quiet_status,emphasize_verification=excluded.emphasize_verification,updated_at=excluded.updated_at`, p.ProfileID, p.ProtectFocus, p.MaxActiveProjects, p.WorkspaceMode, p.VisibleLanes, p.CurrentProjectID, p.AttentionAperture, p.MemoryAnchor, p.TimeAnchors, p.FirstStepSupport, p.SwitchGuard, p.ReduceMotion, p.LargeText, p.PlainLanguage, p.CaptureShelf, p.QuietStatus, p.EmphasizeVerification, formatTime(p.UpdatedAt))
	return err
}

func (s *Store) PortfolioPreferences(ctx context.Context, profileID string) (PortfolioPreferences, error) {
	var p PortfolioPreferences
	var updated string
	err := s.db.QueryRowContext(ctx, `SELECT profile_id,protect_focus,max_active_projects,workspace_mode,visible_lanes,current_project_id,attention_aperture,memory_anchor,time_anchors,first_step_support,switch_guard,reduce_motion,large_text,plain_language,capture_shelf,quiet_status,emphasize_verification,updated_at FROM portfolio_preferences WHERE profile_id=?`, profileID).Scan(&p.ProfileID, &p.ProtectFocus, &p.MaxActiveProjects, &p.WorkspaceMode, &p.VisibleLanes, &p.CurrentProjectID, &p.AttentionAperture, &p.MemoryAnchor, &p.TimeAnchors, &p.FirstStepSupport, &p.SwitchGuard, &p.ReduceMotion, &p.LargeText, &p.PlainLanguage, &p.CaptureShelf, &p.QuietStatus, &p.EmphasizeVerification, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return PortfolioPreferences{ProfileID: profileID, WorkspaceMode: "adaptive", AttentionAperture: "adaptive", MemoryAnchor: true, PlainLanguage: true, CaptureShelf: true, EmphasizeVerification: true}, nil
	}
	if err != nil {
		return PortfolioPreferences{}, err
	}
	p.UpdatedAt, err = parseTime(updated)
	return p, err
}

func (s *Store) PutHandoff(ctx context.Context, h HandoffPacket) error {
	if h.ID == "" || h.ProjectID == "" || h.ResumeAction == "" {
		return fmt.Errorf("handoff id, project id, and resume action are required")
	}
	now := time.Now().UTC()
	if h.CreatedAt.IsZero() {
		h.CreatedAt = now
	}
	if h.UpdatedAt.IsZero() {
		h.UpdatedAt = now
	}
	if h.Status == "" {
		h.Status = "ready"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO handoff_packets(id,project_id,from_work_item_id,summary,open_decision,resume_action,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET summary=excluded.summary,open_decision=excluded.open_decision,resume_action=excluded.resume_action,status=excluded.status,updated_at=excluded.updated_at`, h.ID, h.ProjectID, h.FromWorkItemID, h.Summary, h.OpenDecision, h.ResumeAction, h.Status, formatTime(h.CreatedAt), formatTime(h.UpdatedAt))
	return err
}

func (s *Store) Handoffs(ctx context.Context) ([]HandoffPacket, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,project_id,from_work_item_id,summary,open_decision,resume_action,status,created_at,updated_at FROM handoff_packets ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HandoffPacket
	for rows.Next() {
		var h HandoffPacket
		var created, updated string
		if err := rows.Scan(&h.ID, &h.ProjectID, &h.FromWorkItemID, &h.Summary, &h.OpenDecision, &h.ResumeAction, &h.Status, &created, &updated); err != nil {
			return nil, err
		}
		h.CreatedAt, err = parseTime(created)
		if err != nil {
			return nil, err
		}
		h.UpdatedAt, err = parseTime(updated)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) ConsumeHandoff(ctx context.Context, id string) error {
	if id == "" {
		return fmt.Errorf("handoff id is required")
	}
	result, err := s.db.ExecContext(ctx, `UPDATE handoff_packets SET status='consumed',updated_at=? WHERE id=?`, formatTime(time.Now().UTC()), id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("handoff %q not found", id)
	}
	return nil
}
