// SPDX-License-Identifier: AGPL-3.0-or-later

// Compliance: model risk, fair lending, adverse action, reconsideration,
// retention, erasure, consent, sharing, and jurisdiction.

import { authHeaders, errorOrStatus, type EventAck, jsonHeaders, recordingFetch } from './core';

export type MrmModelKind = 'flow' | 'predictive_model' | 'agent';

export type MrmCoverage = 'tested' | 'failing' | 'none';

export interface MrmValidation {
  coverage: MrmCoverage;
  has_assertions?: boolean;
  assertions_total?: number;
  assertions_passed?: number;
  has_eval_cases?: boolean;
  eval_cases?: number;
  has_baseline?: boolean;
  shadow_diverged?: number;
}

export interface MrmMonitoring {
  decisions: number;
  success_rate: number;
  firing_monitors?: string[];
  drift_psi?: number;
  drift_firing?: boolean;
  slo_met?: boolean;
  prompt_tokens?: number;
  output_tokens?: number;
  cost_usd?: number;
  assist_accepted?: number;
  assist_edited?: number;
  assist_rejected?: number;
  assist_escalated?: number;
  open_incidents?: number;
}

export interface MrmModel {
  kind: MrmModelKind;
  id: string;
  name: string;
  governed_agent?: boolean;
  version: number;
  owner?: string;
  deployments?: Record<string, number>;
  validation: MrmValidation;
  monitoring: MrmMonitoring;
  issues?: string[];
  updated_at: string;
}

export interface MrmReport {
  generated_at: string;
  org: string;
  workspace: string;
  summary: {
    total: number;
    by_kind: Record<string, number>;
    deployed: number;
    unvalidated: number;
    with_issues: number;
  };
  models: MrmModel[];
}

// getMrmReport fetches the model-risk report (admin-gated).
export async function getMrmReport(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<MrmReport> {
  const res = await fetcher('/v1/mrm/report', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/mrm/report');
  }
  const report = (await res.json()) as MrmReport;
  // Go encodes an empty slice as null, and the page reads report.models.length —
  // which threw and blanked the whole model-risk surface for any workspace with no
  // models yet. Normalize once here, as normalizeFlow does for a flow's versions,
  // rather than leaving every consumer to remember a null guard.
  return { ...report, models: report.models ?? [] };
}

// The MRM report as CSV/Markdown text — the page wraps it in a Blob download (an
// <a href> would escape the demo's fetch bridge and 404 on the static host).
export async function mrmReportText(
  key: string,
  format: 'csv' | 'md',
  fetcher: typeof fetch = recordingFetch
): Promise<string> {
  const res = await fetcher(`/v1/mrm/report?format=${format}`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `export mrm report (${format}) failed`);
  }
  return res.text();
}

export interface FairLendingGroup {
  value: string;
  total: number;
  favorable: number;
  adverse: number;
  rate: number;
  air: number;
  reference?: boolean;
  flagged?: boolean;
  small_sample?: boolean;
}

export interface FairLendingReport {
  generated_at: string;
  org: string;
  workspace: string;
  flow_id: string;
  attribute: string;
  favorable: string;
  environment?: string;
  experiment_id?: string;
  cohort?: number;
  arm?: string;
  groups: FairLendingGroup[];
  reference: string;
  min_air: number;
  passes: boolean;
  decisions: number;
  excluded: number;
  two_groups: boolean;
}

export interface FairLendingParams {
  flow: string;
  attribute: string;
  favorable?: string;
  env?: string;
  experiment?: string;
  cohort?: number;
  arm?: string;
}

// fairLendingQuery serializes the report parameters, dropping the blank optionals
// so the request carries only what was set.
function fairLendingQuery(p: FairLendingParams): string {
  const q = new URLSearchParams({ flow: p.flow, attribute: p.attribute });
  if (p.favorable) q.set('favorable', p.favorable);
  if (p.env) q.set('env', p.env);
  if (p.experiment) q.set('experiment', p.experiment);
  if (p.cohort) q.set('cohort', String(p.cohort));
  if (p.arm) q.set('arm', p.arm);
  return q.toString();
}

// getFairLendingReport fetches the disparate-impact report for a flow (admin-gated).
export async function getFairLendingReport(
  key: string,
  params: FairLendingParams,
  fetcher: typeof fetch = recordingFetch
): Promise<FairLendingReport> {
  const res = await fetcher(`/v1/fairlending/report?${fairLendingQuery(params)}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/fairlending/report');
  }
  return (await res.json()) as FairLendingReport;
}

// The report as CSV/Markdown text — the page wraps it in a Blob download (an
// <a href> would escape the demo's fetch bridge and 404 on the static host).
export async function fairLendingReportText(
  key: string,
  params: FairLendingParams,
  format: 'csv' | 'md',
  fetcher: typeof fetch = recordingFetch
): Promise<string> {
  const res = await fetcher(`/v1/fairlending/report?${fairLendingQuery(params)}&format=${format}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, `export fair-lending report (${format}) failed`);
  }
  return res.text();
}

export interface FairLendingConfig {
  flow_id: string;
  attribute: string;
  favorable: string;
  threshold: number;
  updated_at?: string;
  updated_by?: string;
}

// getFairLendingConfig fetches a flow's stored fair-lending config (empty when unset).
export async function getFairLendingConfig(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<FairLendingConfig> {
  const res = await fetcher(`/v1/flows/${encodeURIComponent(flowId)}/fairlending`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'GET fair-lending config');
  }
  return (await res.json()) as FairLendingConfig;
}

// setFairLendingConfig stores a flow's protected-attribute / favorable / threshold (admin).
export async function setFairLendingConfig(
  key: string,
  flowId: string,
  body: { attribute: string; favorable?: string; threshold?: number },
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${encodeURIComponent(flowId)}/fairlending`, {
    method: 'PUT',
    headers: { ...authHeaders(key), 'Content-Type': 'application/json' },
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'PUT fair-lending config');
  }
}

export interface AdverseActionSettings {
  creditor_name: string;
  creditor_address?: string;
  creditor_phone?: string;
  enforcement_agency?: string;
  // Consumer reporting agency, required by FCRA §615(a) for a report-based notice.
  cra_name?: string;
  cra_address?: string;
  cra_phone?: string;
  updated_at?: string;
  updated_by?: string;
}

// AdverseActionIssuance is the durable record that a declined applicant was served
// their notice — proof ECOA/Reg B expects a creditor to keep (who, when, how, citing
// what, the immutable artifact's media type, and its integrity hash).
export interface AdverseActionIssuance {
  decision_id: string;
  subject?: string;
  method: string;
  channel?: string; // the delivery channel, when the method is "channel"
  based_on_consumer_report: boolean;
  principal_reasons: string[];
  content_hash: string;
  hash_algo: string;
  content_type: string;
  issued_at: string;
  issued_by: string;
}

// ADVERSE_ACTION_DELIVERY_KIND is the delivery kind of an issued notice; its
// reference is the decision id.
export const ADVERSE_ACTION_DELIVERY_KIND = 'adverse_action_notice';

// AdverseActionItem is one row of the pending/issued work queue.
export interface AdverseActionItem {
  decision_id: string;
  flow_id: string;
  slug: string;
  subject?: string;
  decided_at: string;
  age_days: number;
  issued: boolean;
  issuance?: AdverseActionIssuance;
}

// getAdverseActionSettings fetches the workspace creditor identification for notices.
export async function getAdverseActionSettings(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AdverseActionSettings> {
  const res = await fetcher('/v1/fairlending/settings', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET adverse-action settings');
  }
  return (await res.json()) as AdverseActionSettings;
}

// setAdverseActionSettings stores the workspace creditor identification (admin).
export async function setAdverseActionSettings(
  key: string,
  body: AdverseActionSettings,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher('/v1/fairlending/settings', {
    method: 'PUT',
    headers: { ...authHeaders(key), 'Content-Type': 'application/json' },
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'PUT adverse-action settings');
  }
}

// adverseActionNotice fetches the ECOA / Reg B notice for a declined decision as text
// (wrapped in a Blob download by the caller, so it survives the demo's fetch bridge).
export async function adverseActionNotice(
  key: string,
  decisionId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<string> {
  const res = await fetcher(`/v1/decisions/${encodeURIComponent(decisionId)}/adverse-action`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'generate adverse-action notice');
  }
  return res.text();
}

// issuedAdverseActionNotice fetches the exact immutable artifact retained when the
// notice was recorded as served; it never re-renders from current settings.
export async function issuedAdverseActionNotice(
  key: string,
  decisionId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<string> {
  const res = await fetcher(
    `/v1/decisions/${encodeURIComponent(decisionId)}/adverse-action/issued`,
    { headers: authHeaders(key) }
  );
  if (!res.ok) {
    return errorOrStatus(res, 'download issued adverse-action artifact');
  }
  return res.text();
}

// getAdverseAction fetches the rendered notice plus any recorded issuance as JSON. The
// consumerReport flag adds the FCRA §615(a) disclosures to the rendered preview.
export async function getAdverseAction(
  key: string,
  decisionId: string,
  consumerReport = false,
  fetcher: typeof fetch = recordingFetch
): Promise<{ notice: string; issuance?: AdverseActionIssuance }> {
  const q = consumerReport ? '&consumer_report=true' : '';
  const res = await fetcher(
    `/v1/decisions/${encodeURIComponent(decisionId)}/adverse-action?format=json${q}`,
    { headers: authHeaders(key) }
  );
  if (!res.ok) {
    return errorOrStatus(res, 'get adverse-action');
  }
  return (await res.json()) as { notice: string; issuance?: AdverseActionIssuance };
}

// issueAdverseAction issues the notice for a declined decision, optionally marking
// it as based on a consumer report (FCRA). With the "channel" method the platform
// sends the issued bytes to the named delivery channel and the answer names the
// delivery; with any other method it records the issuer's statement of how the
// notice was served.
export async function issueAdverseAction(
  key: string,
  decisionId: string,
  body: { method: string; channel?: string; based_on_consumer_report: boolean },
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck & { delivery_id?: string }> {
  const res = await fetcher(
    `/v1/decisions/${encodeURIComponent(decisionId)}/adverse-action/issue`,
    { method: 'POST', headers: jsonHeaders(key), body: JSON.stringify(body) }
  );
  if (!res.ok) {
    return errorOrStatus(res, 'issue adverse-action notice');
  }
  return (await res.json()) as EventAck & { delivery_id?: string };
}

// listAdverseActions returns the declined decisions and their notice status — the work
// queue. status 'pending' returns declines not yet served; 'issued' those served.
export async function listAdverseActions(
  key: string,
  status: 'pending' | 'issued' | '' = '',
  fetcher: typeof fetch = recordingFetch
): Promise<AdverseActionItem[]> {
  const q = status ? `?status=${status}` : '';
  const res = await fetcher(`/v1/adverse-actions${q}`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'list adverse-actions');
  }
  return ((await res.json()) as { adverse_actions: AdverseActionItem[] }).adverse_actions ?? [];
}

// Reconsideration is the human review of a solely-automated adverse decision — the
// Art. 22 / ECOA record that a person, not the model, upheld or overturned the decline.
export interface Reconsideration {
  decision_id: string;
  subject?: string;
  basis: string;
  outcome: string;
  rationale: string;
  reviewed_at: string;
  reviewed_by: string;
}

// decisionExplanation fetches the GDPR Art. 22 subject-facing explanation of a decision
// (how it was made, the factors, the subject's rights) as Markdown text, for the caller
// to download as a Blob.
export async function decisionExplanation(
  key: string,
  decisionId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<string> {
  const res = await fetcher(`/v1/decisions/${encodeURIComponent(decisionId)}/explanation`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'get decision explanation');
  }
  return res.text();
}

// getReconsideration returns the recorded human review for a decision, if any.
export async function getReconsideration(
  key: string,
  decisionId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Reconsideration | null> {
  const res = await fetcher(`/v1/decisions/${encodeURIComponent(decisionId)}/reconsideration`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'get reconsideration');
  }
  const body = (await res.json()) as { reviewed: boolean; review?: Reconsideration };
  return body.reviewed ? (body.review ?? null) : null;
}

// recordReconsideration logs a human review (upheld/overturned + rationale) of an
// automated decline. Rejected unless the decision is a completed, solely-automated
// decline (the Art. 22 predicate).
export async function recordReconsideration(
  key: string,
  decisionId: string,
  body: { basis: string; outcome: string; rationale: string },
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  const res = await fetcher(`/v1/decisions/${encodeURIComponent(decisionId)}/reconsideration`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'record reconsideration');
  }
  return (await res.json()) as EventAck;
}

// Contest is a subject's dispute of an automated decision — opened when logged, and
// resolved once a human review is recorded for the same decision.
export interface Contest {
  decision_id: string;
  subject?: string;
  channel: string;
  note?: string;
  received_at: string;
  received_by: string;
  resolved: boolean;
  resolved_at?: string;
}

// getContest returns the contest for a decision, if one has been logged.
export async function getContest(
  key: string,
  decisionId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Contest | null> {
  const res = await fetcher(`/v1/decisions/${encodeURIComponent(decisionId)}/contest`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'get contest');
  }
  const body = (await res.json()) as { contested: boolean; contest?: Contest };
  return body.contested ? (body.contest ?? null) : null;
}

// recordContest logs that a subject contested an automated decline (their right to
// contest), by the channel they used. A later human review resolves it.
export async function recordContest(
  key: string,
  decisionId: string,
  body: { channel: string; note?: string },
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  const res = await fetcher(`/v1/decisions/${encodeURIComponent(decisionId)}/contest`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'record contest');
  }
  return (await res.json()) as EventAck;
}

// listContests returns the tenant's contests. status 'open' returns those awaiting a
// review; 'resolved' those a review has closed.
export async function listContests(
  key: string,
  status: 'open' | 'resolved' | '' = '',
  fetcher: typeof fetch = recordingFetch
): Promise<Contest[]> {
  const q = status ? `?status=${status}` : '';
  const res = await fetcher(`/v1/contests${q}`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'list contests');
  }
  return ((await res.json()) as { contests: Contest[] }).contests ?? [];
}

// listReconsiderations returns every recorded human review for the tenant (the audit
// trail behind the compliance surface).
export async function listReconsiderations(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Reconsideration[]> {
  const res = await fetcher('/v1/reconsiderations', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'list reconsiderations');
  }
  return ((await res.json()) as { reconsiderations: Reconsideration[] }).reconsiderations ?? [];
}

// LegalHold suspends erasure/retention for a subject under an investigation or dispute.
export interface LegalHold {
  subject: string;
  reason?: string;
  since: string;
}

// RetentionPolicy is the workspace's retention window (0 = keep indefinitely).
export interface RetentionPolicy {
  retention_days: number;
}

// ErasureStatus reports the independent crypto-shred and legal-hold states for
// one subject. Statutory retention is served by getRetentionStatus below because
// it is derived from regulatory records rather than the key vault.
export interface ErasureStatus {
  subject: string;
  erased: boolean;
  held: boolean;
}

export interface RetentionSweepResult {
  erased: number;
  held: number;
  statutory_retained: number;
  max_age_days: number;
}

// exportComplianceRegister fetches a compliance register (adverse-actions,
// reconsiderations, or consent) as CSV or Markdown text, for the caller to download
// as a Blob — the examiner-ready artifact behind the compliance dashboard.
export async function exportComplianceRegister(
  key: string,
  register: 'adverse-actions' | 'reconsiderations' | 'consent',
  format: 'csv' | 'md' = 'csv',
  fetcher: typeof fetch = recordingFetch
): Promise<string> {
  const res = await fetcher(`/v1/compliance/registers/${register}?format=${format}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, `export ${register} register`);
  }
  return res.text();
}

// listLegalHolds returns the tenant's active legal holds (admin).
export async function listLegalHolds(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<LegalHold[]> {
  const res = await fetcher('/v1/erasure/holds', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'list legal holds');
  }
  return ((await res.json()) as { held: LegalHold[] }).held ?? [];
}

// getRetentionPolicy returns the workspace retention window (admin).
export async function getRetentionPolicy(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<RetentionPolicy> {
  const res = await fetcher('/v1/erasure/retention-policy', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'get retention policy');
  }
  return (await res.json()) as RetentionPolicy;
}

// listErasedSubjects returns the subject keys that have been crypto-shredded (admin).
export async function listErasedSubjects(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<string[]> {
  const res = await fetcher('/v1/erasure/subjects', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'list erased subjects');
  }
  return ((await res.json()) as { erased: string[] }).erased ?? [];
}

// getErasureStatus returns whether one subject has been crypto-shredded or is
// protected by a manual legal hold (admin).
export async function getErasureStatus(
  key: string,
  subject: string,
  fetcher: typeof fetch = recordingFetch
): Promise<ErasureStatus> {
  const res = await fetcher(`/v1/erasure/subjects/${encodeURIComponent(subject)}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'get erasure status');
  }
  return (await res.json()) as ErasureStatus;
}

// holdErasureSubject places a legal hold on an existing subject key (admin).
export async function holdErasureSubject(
  key: string,
  subject: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/erasure/subjects/${encodeURIComponent(subject)}/hold`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ reason })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'place legal hold');
  }
}

// releaseErasureSubject deliberately lifts a legal hold (admin).
export async function releaseErasureSubject(
  key: string,
  subject: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/erasure/subjects/${encodeURIComponent(subject)}/release`, {
    method: 'POST',
    headers: jsonHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'release legal hold');
  }
}

// eraseSubject permanently destroys a subject's encryption key (admin).
export async function eraseSubject(
  key: string,
  subject: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/erasure/subjects/${encodeURIComponent(subject)}`, {
    method: 'POST',
    headers: jsonHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'erase subject');
  }
}

// setRetentionPolicy stores the scheduled retention window. Zero disables it;
// this call never performs an erasure itself.
export async function setRetentionPolicy(
  key: string,
  retentionDays: number,
  fetcher: typeof fetch = recordingFetch
): Promise<RetentionPolicy> {
  const res = await fetcher('/v1/erasure/retention-policy', {
    method: 'PUT',
    headers: jsonHeaders(key),
    body: JSON.stringify({ retention_days: retentionDays })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'set retention policy');
  }
  return (await res.json()) as RetentionPolicy;
}

// runRetentionSweep immediately crypto-shreds every eligible subject older than
// the requested window, while preserving manual holds and statutory retention.
export async function runRetentionSweep(
  key: string,
  maxAgeDays: number,
  fetcher: typeof fetch = recordingFetch
): Promise<RetentionSweepResult> {
  const res = await fetcher(`/v1/erasure/retention?max_age_days=${maxAgeDays}`, {
    method: 'POST',
    headers: jsonHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'run retention sweep');
  }
  return (await res.json()) as RetentionSweepResult;
}

// ConsentEvidence is the proof backing a grant — the document/audit-trail a regulator
// asks the controller to produce. The signed artifact stays in the controller's own
// system of record; we hold a tamper-evident reference (content hash) and the capture
// metadata, so the bytes never leave the tenant (data residency).
export interface ConsentEvidence {
  method?: string;
  reference?: string;
  content_hash?: string;
  hash_algo?: string;
  notice_version?: string;
}

export interface ConsentRecord {
  subject: string;
  purpose: string;
  granted: boolean;
  active: boolean;
  basis?: string;
  granted_at?: string;
  withdrawn_at?: string;
  expires_at?: string;
  evidence?: ConsentEvidence;
  updated_by: string;
}

// getConsents lists a data subject's consent records across purposes (the subject is
// opaque — the decide integration keys it as "type/id").
export async function getConsents(
  key: string,
  subject: string,
  fetcher: typeof fetch = recordingFetch
): Promise<ConsentRecord[]> {
  const res = await fetcher(`/v1/consent?subject=${encodeURIComponent(subject)}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/consent');
  }
  return ((await res.json()) as { consents: ConsentRecord[] }).consents ?? [];
}

// listConsentRecords returns every consent/lawful-basis record in the tenant — the
// cross-subject view for the compliance surface (per-subject getConsents answers a DSAR).
export async function listConsentRecords(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<ConsentRecord[]> {
  const res = await fetcher('/v1/consent/records', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'list consent records');
  }
  return ((await res.json()) as { consents: ConsentRecord[] }).consents ?? [];
}

// grantConsent records a subject's consent for a purpose. Provided by the operating
// business's staff (a bank/insurer/fintech employee), not the end customer.
export async function grantConsent(
  key: string,
  body: {
    subject: string;
    purpose: string;
    basis?: string;
    expires_at?: string;
    evidence?: ConsentEvidence;
  },
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  const res = await fetcher('/v1/consent/grant', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/consent/grant');
  }
  return (await res.json()) as EventAck;
}

export async function withdrawConsent(
  key: string,
  body: { subject: string; purpose: string; reason?: string },
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  const res = await fetcher('/v1/consent/withdraw', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/consent/withdraw');
  }
  return (await res.json()) as EventAck;
}

// SharingRecord is a subject's GLBA election to stop (or resume) NPI sharing with
// nonaffiliated third parties — the opt-out mirror of a consent record.
export interface SharingRecord {
  subject: string;
  opted_out: boolean;
  reason?: string;
  opted_out_at?: string;
  updated_at: string;
  updated_by: string;
}

export interface SharingStatus {
  opted_out: boolean;
  record?: SharingRecord;
}

// getSharingStatus returns a subject's sharing opt-out state.
export async function getSharingStatus(
  key: string,
  subject: string,
  fetcher: typeof fetch = recordingFetch
): Promise<SharingStatus> {
  const res = await fetcher(`/v1/sharing?subject=${encodeURIComponent(subject)}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/sharing');
  }
  return (await res.json()) as SharingStatus;
}

// optOutSharing records a subject's election to stop NPI sharing (GLBA §6802).
export async function optOutSharing(
  key: string,
  body: { subject: string; reason?: string },
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher('/v1/sharing/opt-out', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/sharing/opt-out');
  }
}

// optInSharing rescinds a subject's prior opt-out (opting back in to sharing).
export async function optInSharing(
  key: string,
  subject: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher('/v1/sharing/opt-in', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ subject })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/sharing/opt-in');
  }
}

// JurisdictionSetting is the data-protection / fair-lending regimes a workspace operates
// under — which law the automated-decision explanation cites.
export interface JurisdictionSetting {
  regimes: string[]; // any of 'eu' | 'uk' | 'us'
  configured: boolean;
  updated_at?: string;
  updated_by?: string;
}

// getJurisdiction returns the workspace's applicable regimes (defaults to all when unset).
export async function getJurisdiction(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<JurisdictionSetting> {
  const res = await fetcher('/v1/compliance/jurisdiction', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'get jurisdiction');
  }
  return (await res.json()) as JurisdictionSetting;
}

// setJurisdiction replaces the workspace's applicable regimes (admin).
export async function setJurisdiction(
  key: string,
  regimes: string[],
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher('/v1/compliance/jurisdiction', {
    method: 'PUT',
    headers: jsonHeaders(key),
    body: JSON.stringify({ regimes })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'set jurisdiction');
  }
}

// RetentionStatus is how long a subject's compliance records must be kept, and thus
// whether the subject may be erased (GDPR Art. 17(3)(b) exempts required retention).
export interface RetentionStatus {
  subject: string;
  retained: boolean;
  retain_until?: string;
  items: { kind: string; record_id: string; basis: string; retain_until: string }[];
}

// getRetentionStatus returns a subject's statutory record-retention status.
export async function getRetentionStatus(
  key: string,
  subject: string,
  fetcher: typeof fetch = recordingFetch
): Promise<RetentionStatus> {
  const res = await fetcher(`/v1/retention?subject=${encodeURIComponent(subject)}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/retention');
  }
  return (await res.json()) as RetentionStatus;
}

// listSharingRecords returns every sharing record in the tenant (the compliance view).
export async function listSharingRecords(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<SharingRecord[]> {
  const res = await fetcher('/v1/sharing/records', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'list sharing records');
  }
  return ((await res.json()) as { records: SharingRecord[] }).records ?? [];
}
