// SPDX-License-Identifier: AGPL-3.0-or-later

package server_test

import (
	"net/http"
	"strings"
	"testing"
)

// A case type that requires a decision record before a case can be closed.
var decisionEvidenceType = map[string]any{
	"key": "edd", "name": "Enhanced due diligence", "initial_state": "intake",
	"fields":      []map[string]any{{"key": "country", "label": "Country", "kind": "string", "required": true}},
	"transitions": []map[string]any{{"from": "intake", "to": "resolved"}},
	"dispositions": []map[string]any{{
		"key": "clear", "label": "Clear", "reason_codes": []string{"verified"}, "terminal_state": "resolved",
	}},
	"priorities": []string{"normal"},
	"service_calendar": map[string]any{
		"timezone": "UTC", "weekdays": []int{1, 2, 3, 4, 5}, "start_hour": 9, "end_hour": 17, "sla_hours": 8,
	},
	"evidence_requirements": []map[string]any{{
		"key": "decision_record", "label": "Decision record", "kinds": []string{"decision"}, "required": true,
	}},
	"layouts": []map[string]any{},
}

func TestACaseRequiringADecisionIsNotClosedOnALinkToOneThatDoesNotExist(t *testing.T) {
	d := boot(t)
	acme := d.organization("acme", "alice")
	globex := d.organization("globex", "gina")

	// A real decision in each organization.
	decided := func(as credential) string {
		t.Helper()
		d.deployedFlow(as, "offers")
		out := d.want(as, http.MethodPost, "/v1/flows/offers/sandbox/decide",
			map[string]any{"data": map[string]any{"x": 1}}, http.StatusOK)
		decisionID, _ := out["decision_id"].(string)
		if decisionID == "" {
			t.Fatalf("no decision id in %v", out)
		}
		return decisionID
	}
	ours, theirs := decided(acme), decided(globex)

	d.want(acme, http.MethodPost, "/v1/case-types", decisionEvidenceType, http.StatusAccepted)
	opened := d.want(acme, http.MethodPost, "/v1/cases", map[string]any{
		"company_name": "Initech", "case_type": "edd", "context": map[string]any{"country": "RO"},
	}, http.StatusCreated)
	caseID, _ := opened["case_id"].(string)
	link := func(evidenceID, decisionID string, status int) map[string]any {
		t.Helper()
		return d.want(acme, http.MethodPost, "/v1/cases/"+caseID+"/evidence", map[string]any{
			"evidence_id": evidenceID, "requirement": "decision_record",
			"kind": "decision", "subject_type": "decision", "subject_id": decisionID, "label": "Decision record",
		}, status)
	}
	closeCase := func(status int) {
		t.Helper()
		d.want(acme, http.MethodPost, "/v1/cases/"+caseID+"/disposition",
			map[string]any{"disposition": "clear", "reason_code": "verified", "note": "checked"}, status)
	}

	closeCase(http.StatusBadRequest)
	refusal := link("invented", "no-such-decision", http.StatusBadRequest)
	if message, _ := refusal["error"].(string); !strings.Contains(message, "names no decision") {
		t.Fatalf("refusal = %v", refusal)
	}
	// Another organization's decision is not a record in this one.
	link("borrowed", theirs, http.StatusBadRequest)
	closeCase(http.StatusBadRequest)
	still := d.want(acme, http.MethodGet, "/v1/cases/"+caseID, nil, http.StatusOK)
	if evidence, _ := still["evidence"].([]any); len(evidence) != 0 || still["disposition"] != nil {
		t.Fatalf("case after refused links = %v", still)
	}

	link("real", ours, http.StatusAccepted)
	closeCase(http.StatusAccepted)
	closed := d.want(acme, http.MethodGet, "/v1/cases/"+caseID, nil, http.StatusOK)
	if closed["disposition"] != "clear" || closed["status"] != "resolved" {
		t.Fatalf("closed case = %v", closed)
	}
}
