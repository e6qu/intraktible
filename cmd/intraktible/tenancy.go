// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/e6qu/intraktible/client"
	"github.com/e6qu/intraktible/tenancy/domain"
)

type tenancyConnectionFlags struct {
	serverURL *string
	apiKey    *string
}

func bindTenancyConnection(fs *flag.FlagSet) tenancyConnectionFlags {
	return tenancyConnectionFlags{
		serverURL: fs.String("server", "http://localhost:8080", "intraktible server URL"),
		apiKey:    fs.String("api-key", os.Getenv("INTRAKTIBLE_API_KEY"), "API key"),
	}
}

func (flags tenancyConnectionFlags) client() *client.Client {
	return client.New(*flags.serverURL, *flags.apiKey)
}

func tenancyCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(
			"tenancy: command required (orgs|create-org|get-org|configure-org|suspend-org|" +
				"resume-org|delete-org|workspaces|create-workspace|get-workspace|configure-workspace|" +
				"suspend-workspace|resume-workspace|delete-workspace|memberships|grant-membership|" +
				"revoke-membership|suspend-membership|resume-membership|set-membership-role|" +
				"usage|sso-bindings|bind-sso|unbind-sso)",
		)
	}
	switch args[0] {
	case "orgs":
		return tenancyListOrgs(args[1:])
	case "create-org":
		return tenancyCreateOrg(args[1:])
	case "get-org":
		return tenancyGetOrg(args[1:])
	case "configure-org", "suspend-org", "resume-org", "delete-org":
		return tenancyOrgAction(args[0], args[1:])
	case "workspaces":
		return tenancyListOrgs2(args[1:])
	case "create-workspace":
		return tenancyCreateWorkspace(args[1:])
	case "get-workspace":
		return tenancyGetWorkspace(args[1:])
	case "configure-workspace", "suspend-workspace", "resume-workspace", "delete-workspace":
		return tenancyWorkspaceAction(args[0], args[1:])
	case "memberships":
		return tenancyListMemberships(args[1:])
	case "grant-membership":
		return tenancyGrantMembership(args[1:])
	case "revoke-membership", "suspend-membership", "resume-membership", "set-membership-role":
		return tenancyMembershipAction(args[0], args[1:])
	case "usage":
		return tenancyUsage(args[1:])
	case "sso-bindings":
		return tenancyListSSOBindings(args[1:])
	case "bind-sso":
		return tenancyBindSSO(args[1:])
	case "unbind-sso":
		return tenancyUnbindSSO(args[1:])
	default:
		return fmt.Errorf("tenancy: unknown command %q", args[0])
	}
}

func tenancyListOrgs(args []string) error {
	fs := flag.NewFlagSet("tenancy orgs", flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	items, err := connection.client().ListOrganizations(context.Background())
	if err != nil {
		return err
	}
	return printJSON(items)
}

func tenancyCreateOrg(args []string) error {
	fs := flag.NewFlagSet("tenancy create-org", flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	key := fs.String("key", "", "organization key (URL-safe slug)")
	display := fs.String("display", "", "organization display name")
	quotas := bindOrgQuotas(fs)
	adminActor := fs.String("admin-actor", "", "initial admin actor")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *key == "" || *display == "" || *adminActor == "" {
		return errors.New("tenancy create-org: --key, --display, and --admin-actor are required")
	}
	created, err := connection.client().CreateOrganization(context.Background(), client.TenancyOrgCreateRequest{
		Key: *key, Display: *display, AdminActor: *adminActor,
		Config: quotas.config(),
	})
	if err != nil {
		return err
	}
	return printJSON(created)
}

// orgQuotaFlags are an organization's quotas. A configure command replaces all
// of them, so a flag left out sets that quota to no limit.
type orgQuotaFlags struct {
	maxWorkspaces *int
	maxDecisions  *int64
	maxArtifacts  *int64
}

func bindOrgQuotas(fs *flag.FlagSet) orgQuotaFlags {
	return orgQuotaFlags{
		maxWorkspaces: fs.Int("max-workspaces", 0, "workspace quota (0 = no limit)"),
		maxDecisions:  fs.Int64("max-decisions", 0, "decisions per UTC month across the organization (0 = no limit)"),
		maxArtifacts:  fs.Int64("max-artifacts", 0, "model artifacts across the organization (0 = no limit)"),
	}
}

func (f orgQuotaFlags) config() domain.OrganizationConfig {
	return domain.OrganizationConfig{
		MaxWorkspaces: *f.maxWorkspaces, MaxDecisions: *f.maxDecisions, MaxArtifacts: *f.maxArtifacts,
	}
}

type workspaceQuotaFlags struct {
	maxDecisions *int64
	maxArtifacts *int64
}

func bindWorkspaceQuotas(fs *flag.FlagSet) workspaceQuotaFlags {
	return workspaceQuotaFlags{
		maxDecisions: fs.Int64("max-decisions", 0, "decisions per UTC month in the workspace (0 = no limit)"),
		maxArtifacts: fs.Int64("max-artifacts", 0, "model artifacts in the workspace (0 = no limit)"),
	}
}

func (f workspaceQuotaFlags) config() domain.WorkspaceConfig {
	return domain.WorkspaceConfig{MaxDecisions: *f.maxDecisions, MaxArtifacts: *f.maxArtifacts}
}

func tenancyGetOrg(args []string) error {
	fs := flag.NewFlagSet("tenancy get-org", flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	org := fs.String("org", "", "organization key")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *org == "" {
		return errors.New("tenancy get-org: --org is required")
	}
	item, err := connection.client().GetOrganization(context.Background(), *org)
	if err != nil {
		return err
	}
	return printJSON(item)
}

func tenancyOrgAction(command string, args []string) error {
	fs := flag.NewFlagSet("tenancy "+command, flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	org := fs.String("org", "", "organization key")
	reason := fs.String("reason", "", "reason (suspend/delete)")
	quotas := bindOrgQuotas(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *org == "" {
		return fmt.Errorf("tenancy %s: --org is required", command)
	}
	c := connection.client()
	ctx := context.Background()
	var result any
	var err error
	switch command {
	case "configure-org":
		result, err = c.ConfigureOrganization(ctx, *org, quotas.config())
	case "suspend-org":
		result, err = c.SuspendOrganization(ctx, *org, *reason)
	case "resume-org":
		result, err = c.ResumeOrganization(ctx, *org)
	case "delete-org":
		result, err = c.DeleteOrganization(ctx, *org, *reason)
	default:
		return fmt.Errorf("tenancy: unknown org action %q", command)
	}
	if err != nil {
		return err
	}
	return printJSON(result)
}

func tenancyListOrgs2(args []string) error {
	fs := flag.NewFlagSet("tenancy workspaces", flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	org := fs.String("org", "", "organization key")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *org == "" {
		return errors.New("tenancy workspaces: --org is required")
	}
	items, err := connection.client().ListWorkspaces(context.Background(), *org)
	if err != nil {
		return err
	}
	return printJSON(items)
}

func tenancyCreateWorkspace(args []string) error {
	fs := flag.NewFlagSet("tenancy create-workspace", flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	org := fs.String("org", "", "organization key")
	key := fs.String("key", "", "workspace key")
	display := fs.String("display", "", "workspace display name")
	quotas := bindWorkspaceQuotas(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *org == "" || *key == "" || *display == "" {
		return errors.New("tenancy create-workspace: --org, --key, and --display are required")
	}
	result, err := connection.client().CreateWorkspace(
		context.Background(), *org, *key, *display, quotas.config(),
	)
	if err != nil {
		return err
	}
	return printJSON(result)
}

func tenancyGetWorkspace(args []string) error {
	return tenancyOrgScopedRead(args, "tenancy get-workspace",
		func(c *client.Client, org, workspace string) (any, error) {
			return c.GetWorkspace(context.Background(), org, workspace)
		})
}

// tenancyOrgScopedRead implements the shared "--org --workspace required, then one
// client read, then print" shape used by the workspace and membership reads.
func tenancyOrgScopedRead(
	args []string,
	command string,
	read func(c *client.Client, org, workspace string) (any, error),
) error {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	org := fs.String("org", "", "organization key")
	workspace := fs.String("workspace", "", "workspace key")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *org == "" || *workspace == "" {
		return fmt.Errorf("%s: --org and --workspace are required", command)
	}
	item, err := read(connection.client(), *org, *workspace)
	if err != nil {
		return err
	}
	return printJSON(item)
}

func tenancyWorkspaceAction(command string, args []string) error {
	fs := flag.NewFlagSet("tenancy "+command, flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	org := fs.String("org", "", "organization key")
	workspace := fs.String("workspace", "", "workspace key")
	reason := fs.String("reason", "", "reason (suspend/delete)")
	quotas := bindWorkspaceQuotas(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *org == "" || *workspace == "" {
		return fmt.Errorf("tenancy %s: --org and --workspace are required", command)
	}
	c := connection.client()
	ctx := context.Background()
	var result any
	var err error
	switch command {
	case "configure-workspace":
		result, err = c.ConfigureWorkspace(ctx, *org, *workspace, quotas.config())
	case "suspend-workspace":
		result, err = c.SuspendWorkspace(ctx, *org, *workspace, *reason)
	case "resume-workspace":
		result, err = c.ResumeWorkspace(ctx, *org, *workspace)
	case "delete-workspace":
		result, err = c.DeleteWorkspace(ctx, *org, *workspace, *reason)
	default:
		return fmt.Errorf("tenancy: unknown workspace action %q", command)
	}
	if err != nil {
		return err
	}
	return printJSON(result)
}

func tenancyListMemberships(args []string) error {
	return tenancyOrgScopedRead(args, "tenancy memberships",
		func(c *client.Client, org, workspace string) (any, error) {
			return c.ListMemberships(context.Background(), org, workspace)
		})
}

func tenancyGrantMembership(args []string) error {
	fs := flag.NewFlagSet("tenancy grant-membership", flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	org := fs.String("org", "", "organization key")
	workspace := fs.String("workspace", "", "workspace key")
	actor := fs.String("actor", "", "actor identity")
	role := fs.String("role", "", "role (viewer|operator|editor|approver|admin)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *org == "" || *workspace == "" || *actor == "" || *role == "" {
		return errors.New("tenancy grant-membership: --org, --workspace, --actor, and --role are required")
	}
	result, err := connection.client().GrantMembership(
		context.Background(), *org, *workspace, *actor, domain.MembershipRole(*role),
	)
	if err != nil {
		return err
	}
	return printJSON(result)
}

func tenancyMembershipAction(command string, args []string) error {
	fs := flag.NewFlagSet("tenancy "+command, flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	org := fs.String("org", "", "organization key")
	workspace := fs.String("workspace", "", "workspace key")
	actor := fs.String("actor", "", "actor identity")
	reason := fs.String("reason", "", "reason (revoke/suspend)")
	role := fs.String("role", "", "role (set-membership-role)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *org == "" || *workspace == "" || *actor == "" {
		return fmt.Errorf("tenancy %s: --org, --workspace, and --actor are required", command)
	}
	c := connection.client()
	ctx := context.Background()
	var result any
	var err error
	switch command {
	case "revoke-membership", "suspend-membership":
		if strings.TrimSpace(*reason) == "" {
			return fmt.Errorf("tenancy %s: --reason is required", command)
		}
		if command == "revoke-membership" {
			result, err = c.RevokeMembership(ctx, *org, *workspace, *actor, *reason)
		} else {
			result, err = c.SuspendMembership(ctx, *org, *workspace, *actor, *reason)
		}
	case "resume-membership":
		result, err = c.ResumeMembership(ctx, *org, *workspace, *actor)
	case "set-membership-role":
		if *role == "" {
			return errors.New("tenancy set-membership-role: --role is required")
		}
		result, err = c.ChangeMembershipRole(ctx, *org, *workspace, *actor, domain.MembershipRole(*role))
	default:
		return fmt.Errorf("tenancy: unknown membership action %q", command)
	}
	if err != nil {
		return err
	}
	return printJSON(result)
}

// tenancyUsage prints an organization's usage against its quotas, or one
// workspace's when --workspace is given.
func tenancyUsage(args []string) error {
	fs := flag.NewFlagSet("tenancy usage", flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	org := fs.String("org", "", "organization key")
	workspace := fs.String("workspace", "", "workspace key (omit for the whole organization)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *org == "" {
		return errors.New("tenancy usage: --org is required")
	}
	if *workspace != "" {
		report, err := connection.client().WorkspaceUsage(context.Background(), *org, *workspace)
		if err != nil {
			return err
		}
		return printJSON(report)
	}
	report, err := connection.client().OrganizationUsage(context.Background(), *org)
	if err != nil {
		return err
	}
	return printJSON(report)
}

func tenancyListSSOBindings(args []string) error {
	fs := flag.NewFlagSet("tenancy sso-bindings", flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	items, err := connection.client().ListSSOBindings(context.Background())
	if err != nil {
		return err
	}
	return printJSON(items)
}

func tenancyBindSSO(args []string) error {
	fs := flag.NewFlagSet("tenancy bind-sso", flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	provider := fs.String("provider", "", "configured sign-on provider name")
	emailDomain := fs.String("domain", "", "email domain whose users the binding places")
	org := fs.String("org", "", "organization key")
	workspace := fs.String("workspace", domain.MainWorkspace, "workspace key")
	role := fs.String("default-role", string(domain.MembershipViewer), "role a first sign-in is granted")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *provider == "" || *emailDomain == "" || *org == "" {
		return errors.New("tenancy bind-sso: --provider, --domain, and --org are required")
	}
	result, err := connection.client().CreateSSOBinding(context.Background(), domain.SSOBinding{
		Provider: *provider, Domain: *emailDomain, OrgKey: *org, Workspace: *workspace,
		DefaultRole: domain.MembershipRole(*role),
	})
	if err != nil {
		return err
	}
	return printJSON(result)
}

func tenancyUnbindSSO(args []string) error {
	fs := flag.NewFlagSet("tenancy unbind-sso", flag.ContinueOnError)
	connection := bindTenancyConnection(fs)
	provider := fs.String("provider", "", "configured sign-on provider name")
	emailDomain := fs.String("domain", "", "email domain of the binding")
	reason := fs.String("reason", "", "removal reason")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *provider == "" || *emailDomain == "" || strings.TrimSpace(*reason) == "" {
		return errors.New("tenancy unbind-sso: --provider, --domain, and --reason are required")
	}
	result, err := connection.client().RemoveSSOBinding(context.Background(), *provider, *emailDomain, *reason)
	if err != nil {
		return err
	}
	return printJSON(result)
}
