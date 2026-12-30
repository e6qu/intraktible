// SPDX-License-Identifier: AGPL-3.0-or-later

package domain_test

import (
	"strings"
	"testing"
	"time"

	"github.com/e6qu/intraktible/tenancy/domain"
)

func TestWorkRunsOnlyForAnActiveWorkspaceOfAnActiveOrganization(t *testing.T) {
	cases := []struct {
		name  string
		state domain.TenantState
		want  domain.RefusalCode // "" admits
	}{
		{"both active", domain.TenantState{Organization: domain.OrganizationActive, Workspace: domain.WorkspaceActive}, ""},
		{"no organization", domain.TenantState{}, domain.RefusalOrganizationUnknown},
		{
			"organization suspended",
			domain.TenantState{Organization: domain.OrganizationSuspended, Workspace: domain.WorkspaceActive},
			domain.RefusalOrganizationSuspended,
		},
		{
			"organization deleted",
			domain.TenantState{Organization: domain.OrganizationDeleted, Workspace: domain.WorkspaceActive},
			domain.RefusalOrganizationDeleted,
		},
		{"no workspace", domain.TenantState{Organization: domain.OrganizationActive}, domain.RefusalWorkspaceUnknown},
		{
			"workspace suspended",
			domain.TenantState{Organization: domain.OrganizationActive, Workspace: domain.WorkspaceSuspended},
			domain.RefusalWorkspaceSuspended,
		},
		{
			"workspace deleted",
			domain.TenantState{Organization: domain.OrganizationActive, Workspace: domain.WorkspaceDeleted},
			domain.RefusalWorkspaceDeleted,
		},
		{
			// The organization's state is the one reported: resuming the
			// workspace alone would not admit anyone.
			"organization suspended over a suspended workspace",
			domain.TenantState{Organization: domain.OrganizationSuspended, Workspace: domain.WorkspaceSuspended},
			domain.RefusalOrganizationSuspended,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			refusal := tc.state.Runnable("acme", "west")
			if tc.want == "" {
				if refusal != nil {
					t.Fatalf("refused with %q, want admitted", refusal.Code)
				}
				return
			}
			if refusal == nil {
				t.Fatalf("admitted, want %q", tc.want)
			}
			if refusal.Code != tc.want || refusal.RefusalCode() != string(tc.want) {
				t.Fatalf("code = %q, want %q", refusal.Code, tc.want)
			}
			if !strings.Contains(refusal.Error(), "acme") {
				t.Fatalf("the refusal does not name the organization: %q", refusal.Error())
			}
		})
	}
}

func TestOnlyAnActiveMembershipAdmitsAndItGrantsItsOwnRole(t *testing.T) {
	role, refusal := domain.MemberState{Status: domain.MembershipActive, Role: domain.MembershipEditor}.
		Admits("acme", "west", "carol")
	if refusal != nil || role != domain.MembershipEditor {
		t.Fatalf("active editor: role %q, refusal %v", role, refusal)
	}

	refused := map[domain.MembershipStatus]domain.RefusalCode{
		"":                         domain.RefusalMembershipMissing,
		domain.MembershipSuspended: domain.RefusalMembershipSuspended,
		domain.MembershipRemoved:   domain.RefusalMembershipRevoked,
	}
	for status, want := range refused {
		// The role the membership last held must not leak out of a refusal.
		role, refusal := domain.MemberState{Status: status, Role: domain.MembershipAdmin}.
			Admits("acme", "west", "carol")
		if refusal == nil || refusal.Code != want {
			t.Fatalf("status %q: refusal %v, want %q", status, refusal, want)
		}
		if role != "" {
			t.Fatalf("status %q: a refused membership still returned the role %q", status, role)
		}
		if !strings.Contains(refusal.Error(), "carol") {
			t.Fatalf("the refusal does not name the actor: %q", refusal.Error())
		}
	}
}

func TestAQuotaIsExhaustedAtItsLimitAndNeverWhenItHasNone(t *testing.T) {
	cases := []struct {
		limit, used int64
		want        bool
	}{
		{0, 0, false},
		{0, 1_000_000, false}, // 0 is no limit
		{10, 9, false},
		{10, 10, true},
		{10, 11, true},
	}
	for _, tc := range cases {
		if got := domain.Exhausted(tc.limit, tc.used); got != tc.want {
			t.Errorf("Exhausted(limit %d, used %d) = %v, want %v", tc.limit, tc.used, got, tc.want)
		}
	}
}

func TestAQuotaPeriodIsTheUTCMonthWhereverTheRequestWasMade(t *testing.T) {
	// 23:30 on 31 January in New York is already February in UTC: the
	// decision counts against February everywhere, so a replay agrees.
	newYork := time.FixedZone("EST", -5*60*60)
	at := time.Date(2026, time.January, 31, 23, 30, 0, 0, newYork)
	if got := domain.Period(at); got != "2026-02" {
		t.Fatalf("Period = %q, want 2026-02", got)
	}
	if got := domain.Period(time.Date(2026, time.December, 31, 23, 59, 59, 0, time.UTC)); got != "2026-12" {
		t.Fatalf("Period = %q, want 2026-12", got)
	}
}

func TestANegativeQuotaIsRefused(t *testing.T) {
	if err := (domain.OrganizationConfig{MaxWorkspaces: -1}).Validate(); err == nil {
		t.Fatal("a negative workspace quota was accepted")
	}
	if err := (domain.OrganizationConfig{MaxDecisions: -1}).Validate(); err == nil {
		t.Fatal("a negative organization decision quota was accepted")
	}
	if err := (domain.WorkspaceConfig{MaxArtifacts: -1}).Validate(); err == nil {
		t.Fatal("a negative workspace artifact quota was accepted")
	}
	if err := (domain.OrganizationConfig{}).Validate(); err != nil {
		t.Fatalf("no limits at all was refused: %v", err)
	}
}

func TestTenantKeysAreLowercaseSlugs(t *testing.T) {
	for _, key := range []string{"acme", "acme-west", "a1b", strings.Repeat("a", 64)} {
		if err := domain.ValidateOrganization(key, "Acme", domain.OrganizationConfig{}); err != nil {
			t.Errorf("organization key %q refused: %v", key, err)
		}
		if err := domain.ValidateWorkspace("acme", key, "West", domain.WorkspaceConfig{}); err != nil {
			t.Errorf("workspace key %q refused: %v", key, err)
		}
	}
	for _, key := range []string{"", "ab", "Acme", "acme west", "acme/west", "acme_west", strings.Repeat("a", 65)} {
		if err := domain.ValidateOrganization(key, "Acme", domain.OrganizationConfig{}); err == nil {
			t.Errorf("organization key %q accepted", key)
		}
		if err := domain.ValidateWorkspace("acme", key, "West", domain.WorkspaceConfig{}); err == nil {
			t.Errorf("workspace key %q accepted", key)
		}
	}
	if err := domain.ValidateOrganization("acme", "", domain.OrganizationConfig{}); err == nil {
		t.Error("an organization without a display name was accepted")
	}
	if err := domain.ValidateWorkspace("", "west", "West", domain.WorkspaceConfig{}); err == nil {
		t.Error("a workspace without an organization was accepted")
	}
}

func TestAnActorNameCannotBeMistakenForAnother(t *testing.T) {
	for _, actor := range []string{"carol", "carol@acme.com", "svc-ci", "Carol O'Neil"} {
		if err := domain.ValidateActor(actor); err != nil {
			t.Errorf("actor %q refused: %v", actor, err)
		}
	}
	for _, actor := range []string{"", " carol", "carol ", "car\nol", "carol\x00", "carol\x7f", strings.Repeat("a", 255)} {
		if err := domain.ValidateActor(actor); err == nil {
			t.Errorf("actor %q accepted", actor)
		}
	}
	if err := domain.ValidateMembership("acme", "west", "carol", "owner"); err == nil {
		t.Error("a membership with a role that does not exist was accepted")
	}
	if err := domain.ValidateMembership("acme", "", "carol", domain.MembershipViewer); err == nil {
		t.Error("a membership without a workspace was accepted")
	}
	if err := domain.ValidateMembership("acme", "west", "carol", domain.MembershipViewer); err != nil {
		t.Errorf("a well-formed membership was refused: %v", err)
	}
}

func TestASignOnBindingNamesALowercaseDomainAndARealRole(t *testing.T) {
	binding := domain.SSOBinding{
		Provider: "okta", Domain: "acme.com", OrgKey: "acme", Workspace: "main",
		DefaultRole: domain.MembershipViewer,
	}
	if err := binding.Validate(); err != nil {
		t.Fatalf("a well-formed binding was refused: %v", err)
	}
	broken := map[string]func(*domain.SSOBinding){
		"no provider":         func(b *domain.SSOBinding) { b.Provider = "" },
		"no workspace":        func(b *domain.SSOBinding) { b.Workspace = "" },
		"an unknown role":     func(b *domain.SSOBinding) { b.DefaultRole = "owner" },
		"an uppercase domain": func(b *domain.SSOBinding) { b.Domain = "Acme.com" },
		"a single label":      func(b *domain.SSOBinding) { b.Domain = "localhost" },
		"an empty label":      func(b *domain.SSOBinding) { b.Domain = "acme..com" },
		"a leading dash":      func(b *domain.SSOBinding) { b.Domain = "-acme.com" },
		"an address":          func(b *domain.SSOBinding) { b.Domain = "carol@acme.com" },
		"a wildcard":          func(b *domain.SSOBinding) { b.Domain = "*.acme.com" },
	}
	for name, breakIt := range broken {
		candidate := binding
		breakIt(&candidate)
		if err := candidate.Validate(); err == nil {
			t.Errorf("a binding with %s was accepted", name)
		}
	}
}

func TestAnEmailsDomainIsWhatFollowsItsLastAtSign(t *testing.T) {
	cases := map[string]string{
		"carol@acme.com":        "acme.com",
		"Carol@ACME.com":        "acme.com",
		`"a@b"@mail.acme.com`:   "mail.acme.com",
		"carol@sub.acme.com":    "sub.acme.com",
		"carol+tag@acme.co.uk":  "acme.co.uk",
		"someone@else@acme.com": "acme.com",
	}
	for email, want := range cases {
		got, ok := domain.EmailDomain(email)
		if !ok || got != want {
			t.Errorf("EmailDomain(%q) = %q, %v; want %q", email, got, ok, want)
		}
	}
	for _, email := range []string{"", "carol", "@acme.com", "carol@"} {
		if got, ok := domain.EmailDomain(email); ok {
			t.Errorf("EmailDomain(%q) = %q, want none", email, got)
		}
	}
}

func TestASignOnMembershipSaysWhichProviderGrantedIt(t *testing.T) {
	if got := domain.SSOSource("okta"); got != "sso:okta" || got == domain.SourceManual {
		t.Fatalf("SSOSource = %q", got)
	}
}
