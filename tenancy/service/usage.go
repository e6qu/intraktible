// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"errors"
	"net/http"
	"time"

	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/projection"
	"github.com/e6qu/intraktible/tenancy/usage"
)

// WithNow sets the clock that decides which month's usage is the current one.
func (s *Service) WithNow(now func() time.Time) *Service {
	s.now = now
	return s
}

func (s *Service) workspaceUsage(r *http.Request, workspace projection.WorkspaceView, period string) (usage.Report, error) {
	view, err := usage.Workspace(r.Context(), s.store, workspace.OrgKey, workspace.Key)
	if err != nil {
		return usage.Report{}, err
	}
	return view.Report(period, workspace.Config.MaxDecisions, workspace.Config.MaxArtifacts), nil
}

// getOrgUsage reports an organization's usage against its quotas, and each of
// its workspaces'.
func (s *Service) getOrgUsage(w http.ResponseWriter, r *http.Request) {
	if !s.orgAdmin(w, r) {
		return
	}
	org, found, err := readOrg(r.Context(), s.store, r.PathValue("org"))
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, errors.New("tenancy: organization not found"))
		return
	}
	workspaces, err := listWorkspaces(r.Context(), s.store, org.Key)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	period := domain.Period(s.now())
	view, err := usage.Organization(r.Context(), s.store, org.Key)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	organization := view.Report(period, org.Config.MaxDecisions, org.Config.MaxArtifacts)
	organization.Workspaces = &usage.Meter{Limit: int64(org.Config.MaxWorkspaces)}
	perWorkspace := make([]usage.Report, 0, len(workspaces))
	for _, workspace := range workspaces {
		if workspace.Status != domain.WorkspaceDeleted {
			organization.Workspaces.Used++
		}
		item, err := s.workspaceUsage(r, workspace, period)
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		perWorkspace = append(perWorkspace, item)
	}
	httpx.JSON(w, http.StatusOK, usage.OrganizationReport{
		Period: period, Organization: organization, Workspaces: perWorkspace,
	})
}

// getWorkspaceUsage reports one workspace's usage against its quotas.
func (s *Service) getWorkspaceUsage(w http.ResponseWriter, r *http.Request) {
	if !s.workspaceAdmin(w, r) {
		return
	}
	workspace, found, err := readWorkspace(r.Context(), s.store, r.PathValue("org"), r.PathValue("workspace"))
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, errors.New("tenancy: workspace not found"))
		return
	}
	period := domain.Period(s.now())
	item, err := s.workspaceUsage(r, workspace, period)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.JSON(w, http.StatusOK, usage.WorkspaceReport{Period: period, Workspace: item})
}
