// SPDX-License-Identifier: AGPL-3.0-or-later

package command

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	agentevents "github.com/e6qu/intraktible/agent-manager/events"
	"github.com/e6qu/intraktible/case-manager/domain"
	contextevents "github.com/e6qu/intraktible/context-layer/events"
	decisionevents "github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/decision-engine/monitor"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
)

// requireEvidenceSubject refuses an evidence link whose subject is not a
// record in the caller's workspace. The records belong to other modules, so
// they are looked up where every deployment shape shares them: the event log.
//
// What a subject id names, by kind:
//
//	decision   the id of a decision that was started
//	entity     "<entity type>/<entity id>" of a recorded entity
//	agent_run  the id of an agent run that was started or recorded
//	connector  the id of a recorded connector fetch, or a defined connector's name
//	case       the id of another case
//	alert      the id of a monitor that has raised an alert
//
// Caller holds h.mu.
func (h *Handler) requireEvidenceSubject(
	ctx context.Context,
	id identity.Identity,
	caseID string,
	kind domain.EvidenceKind,
	subjectID string,
) error {
	found, err := h.evidenceSubjectExists(ctx, id, caseID, kind, subjectID)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf(
			"case-manager: evidence subject %q names no %s in this workspace",
			subjectID, strings.ReplaceAll(string(kind), "_", " "),
		)
	}
	return nil
}

func (h *Handler) evidenceSubjectExists(
	ctx context.Context,
	id identity.Identity,
	caseID string,
	kind domain.EvidenceKind,
	subjectID string,
) (bool, error) {
	switch kind {
	case domain.EvidenceDecision:
		return h.recorded(ctx, id, decisionevents.StreamDecisions, func(event eventlog.Envelope) (bool, error) {
			if event.Type != decisionevents.TypeDecisionStarted {
				return false, nil
			}
			var started decisionevents.DecisionStarted
			if err := json.Unmarshal(event.Payload, &started); err != nil {
				return false, err
			}
			return started.DecisionID == subjectID, nil
		})
	case domain.EvidenceEntity:
		entityType, entityID, typed := strings.Cut(subjectID, "/")
		if !typed || entityType == "" || entityID == "" {
			return false, fmt.Errorf(
				"case-manager: an entity evidence subject is \"<entity type>/<entity id>\", not %q", subjectID,
			)
		}
		return h.recorded(ctx, id, contextevents.StreamContext, func(event eventlog.Envelope) (bool, error) {
			if event.Type != contextevents.TypeEntityRecorded {
				return false, nil
			}
			var entity contextevents.EntityRecorded
			if err := json.Unmarshal(event.Payload, &entity); err != nil {
				return false, err
			}
			return entity.EntityType == entityType && entity.EntityID == entityID, nil
		})
	case domain.EvidenceAgentRun:
		return h.recorded(ctx, id, agentevents.StreamAgents, func(event eventlog.Envelope) (bool, error) {
			if event.Type != agentevents.TypeAgentRunStarted && event.Type != agentevents.TypeAgentRunRecorded {
				return false, nil
			}
			// Both events carry the run under the same field.
			var run struct {
				RunID string `json:"run_id"`
			}
			if err := json.Unmarshal(event.Payload, &run); err != nil {
				return false, err
			}
			return run.RunID == subjectID, nil
		})
	case domain.EvidenceConnector:
		return h.recorded(ctx, id, contextevents.StreamContext, func(event eventlog.Envelope) (bool, error) {
			switch event.Type {
			case contextevents.TypeConnectorFetched:
				var fetched contextevents.ConnectorFetched
				if err := json.Unmarshal(event.Payload, &fetched); err != nil {
					return false, err
				}
				return fetched.FetchID == subjectID, nil
			case contextevents.TypeConnectorDefined:
				var defined contextevents.ConnectorDefined
				if err := json.Unmarshal(event.Payload, &defined); err != nil {
					return false, err
				}
				return defined.Name == subjectID, nil
			}
			return false, nil
		})
	case domain.EvidenceCase:
		if subjectID == caseID {
			return false, fmt.Errorf("case-manager: case %q cannot be evidence for itself", caseID)
		}
		return h.caseExists(ctx, id, subjectID)
	case domain.EvidenceAlert:
		return h.recorded(ctx, id, monitor.StreamMonitors, func(event eventlog.Envelope) (bool, error) {
			if event.Type != monitor.TypeAlerted {
				return false, nil
			}
			var alerted monitor.Alerted
			if err := json.Unmarshal(event.Payload, &alerted); err != nil {
				return false, err
			}
			return alerted.MonitorID == subjectID, nil
		})
	default:
		return false, fmt.Errorf("case-manager: evidence kind %q cannot be linked", kind)
	}
}

// recorded reports whether any event on one of the caller's streams matches.
func (h *Handler) recorded(
	ctx context.Context,
	id identity.Identity,
	stream string,
	matches func(eventlog.Envelope) (bool, error),
) (bool, error) {
	recorded, err := h.log.ReadTenantStream(ctx, id.Org, id.Workspace, stream, 0)
	if err != nil {
		return false, fmt.Errorf("case-manager: read %s stream: %w", stream, err)
	}
	for _, event := range recorded {
		match, err := matches(event)
		if err != nil {
			return false, fmt.Errorf("case-manager: decode %s seq %d: %w", event.Type, event.Seq, err)
		}
		if match {
			return true, nil
		}
	}
	return false, nil
}
