// SPDX-License-Identifier: AGPL-3.0-or-later

package tenantgate

import (
	"context"
	"fmt"
	"time"

	"github.com/e6qu/intraktible/platform/identity"
)

// Quotas is how a component asks the tenancy control plane whether a tenant
// may take on one more unit of metered work. Each method returns nil when it
// may, a *QuotaRefusal when a quota is exhausted, and any other error when
// the answer could not be read.
type Quotas interface {
	// AdmitDecision is asked before a decision is started at the given time.
	AdmitDecision(ctx context.Context, id identity.Identity, at time.Time) error
	// AdmitArtifact is asked before a model artifact comes into existence.
	AdmitArtifact(ctx context.Context, id identity.Identity, at time.Time) error
}

// QuotaRefusalCode is the code every quota refusal carries.
const QuotaRefusalCode = "quota_exhausted"

// QuotaRefusal is the control plane refusing metered work because a quota is
// used up. Scope says whose quota it is ("organization" or "workspace").
type QuotaRefusal struct {
	Org       string
	Workspace string
	Scope     string
	Quota     string
	// Period is the UTC month ("2006-01") the refusal falls in.
	Period string
	Limit  int64
	Used   int64
}

func (r *QuotaRefusal) Error() string {
	of := "organization " + r.Org
	if r.Scope == "workspace" {
		of = "workspace " + r.Org + "/" + r.Workspace
	}
	return fmt.Sprintf("the %s quota of %s is exhausted: %d of %d used", r.Quota, of, r.Used, r.Limit)
}

// RefusalCode names the refusal for callers that branch on it.
func (*QuotaRefusal) RefusalCode() string { return QuotaRefusalCode }
