// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	terraformEcosystem    = "Terraform"     // a provider, named namespace/type
	terraformCLIEcosystem = "Terraform CLI" // the terraform program a workflow installs
	terraformCLIRepo      = "hashicorp/terraform"
	terraformRegistryHost = "registry.terraform.io"
	terraformLockName     = ".terraform.lock.hcl"
)

var (
	requiredProvidersBlock = regexp.MustCompile(`\brequired_providers\s*\{`)
	providerEntry          = regexp.MustCompile(`(?m)^\s*([A-Za-z0-9_-]+)\s*=\s*(\{|")`)
	providerSource         = regexp.MustCompile(`(?m)^\s*source\s*=\s*"([^"]+)"`)
	lockedProvider         = regexp.MustCompile(`(?m)^provider\s+"([^"]+)"\s*\{`)
	lockedVersion          = regexp.MustCompile(`(?m)^\s*version\s*=\s*"([^"]+)"`)
	lockedHash             = regexp.MustCompile(`"(?:h1|zh):[^"]+"`)
	terraformCLIVersion    = regexp.MustCompile(`(?m)^\s*terraform_version:\s*["']?([^\s"'#]+)`)
	exactVersion           = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
)

// terraformFiles returns the tracked Terraform configuration and provider lock
// files. An untracked lock file pins nothing for anyone else, so it is not read.
func terraformFiles() (map[string]string, error) {
	out, err := exec.Command("git", "ls-files", "--", "*.tf", "*"+terraformLockName).Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	files := map[string]string{}
	for _, name := range strings.Fields(string(out)) {
		text, err := os.ReadFile(name) // #nosec G304 -- names come from git's own file list
		if err != nil {
			return nil, err
		}
		files[name] = string(text)
	}
	return files, nil
}

// blockBody returns the text between the brace that ends at open and the brace
// that closes it, skipping braces inside strings and comments.
func blockBody(text string, open int) (string, error) {
	depth := 1
	for i := open; i < len(text); i++ {
		switch c := text[i]; {
		case c == '"':
			for i++; i < len(text) && text[i] != '"'; i++ {
				if text[i] == '\\' {
					i++
				}
			}
		case c == '#', c == '/' && i+1 < len(text) && text[i+1] == '/':
			for i < len(text) && text[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(text) && text[i+1] == '*':
			end := strings.Index(text[i:], "*/")
			if end < 0 {
				return "", errors.New("unterminated comment")
			}
			i += end + 1
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return text[open:i], nil
			}
		}
	}
	return "", errors.New("unterminated block")
}

// providerAddress spells a provider source in full, as a lock file does.
func providerAddress(source string) (string, error) {
	parts := strings.Split(strings.ToLower(source), "/")
	switch len(parts) {
	case 2:
		return terraformRegistryHost + "/" + parts[0] + "/" + parts[1], nil
	case 3:
		return strings.Join(parts, "/"), nil
	}
	return "", fmt.Errorf("provider source %q is not namespace/type", source)
}

// requiredProviders returns the address of every provider a configuration file
// requires. An entry with no source is refused: which provider it means then
// depends on Terraform's defaults, not on the file.
func requiredProviders(name, text string) ([]string, error) {
	var addresses []string
	for _, at := range requiredProvidersBlock.FindAllStringIndex(text, -1) {
		body, err := blockBody(text, at[1])
		if err != nil {
			return nil, fmt.Errorf("%s: required_providers: %w", name, err)
		}
		// Each entry is `name = { … }`; the scan resumes after an entry's own
		// settings so that they are not read as further entries.
		for rest := 0; ; {
			entry := providerEntry.FindStringSubmatchIndex(body[rest:])
			if entry == nil {
				break
			}
			local, opens := body[rest+entry[2]:rest+entry[3]], rest+entry[5]
			if body[rest+entry[4]:opens] != "{" {
				return nil, fmt.Errorf("%s: provider %q is required without a source", name, local)
			}
			settings, err := blockBody(body, opens)
			if err != nil {
				return nil, fmt.Errorf("%s: provider %q: %w", name, local, err)
			}
			rest = opens + len(settings) + 1
			source := providerSource.FindStringSubmatch(settings)
			if source == nil {
				return nil, fmt.Errorf("%s: provider %q is required without a source", name, local)
			}
			address, err := providerAddress(source[1])
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			addresses = append(addresses, address)
		}
	}
	return addresses, nil
}

// lockedProviders returns the providers a lock file pins, keyed by address.
// Only the public registry is accepted: it is the one whose publish times the
// check can read.
func lockedProviders(name, text string) (map[string]dep, error) {
	locked := map[string]dep{}
	for _, at := range lockedProvider.FindAllStringSubmatchIndex(text, -1) {
		address := text[at[2]:at[3]]
		body, err := blockBody(text, at[1])
		if err != nil {
			return nil, fmt.Errorf("%s: provider %q: %w", name, address, err)
		}
		host, provider, _ := strings.Cut(address, "/")
		if host != terraformRegistryHost || strings.Count(provider, "/") != 1 {
			return nil, fmt.Errorf("%s: provider %q is not from %s, the only registry whose publish times are known",
				name, address, terraformRegistryHost)
		}
		version := lockedVersion.FindStringSubmatch(body)
		if version == nil || !lockedHash.MatchString(body) {
			return nil, fmt.Errorf("%s: provider %q is locked without a version and package checksums", name, address)
		}
		locked[address] = dep{Ecosystem: terraformEcosystem, Name: provider, Version: version[1], Source: name}
	}
	return locked, nil
}

// findTerraform returns every provider a tracked lock file pins. A directory
// whose configuration requires providers must hold a lock file naming each of
// them; without one, `terraform init` takes the newest release on the day.
func findTerraform(files map[string]string) (providers []dep, unpinned []string, err error) {
	locks := map[string]map[string]dep{}
	required := map[string][]string{}
	for name, text := range files {
		dir := path.Dir(name)
		if path.Base(name) == terraformLockName {
			locked, err := lockedProviders(name, text)
			if err != nil {
				return nil, nil, err
			}
			locks[dir] = locked
			for _, d := range locked {
				providers = append(providers, d)
			}
			continue
		}
		addresses, err := requiredProviders(name, text)
		if err != nil {
			return nil, nil, err
		}
		required[dir] = append(required[dir], addresses...)
	}
	for dir, addresses := range required {
		locked, ok := locks[dir]
		if len(addresses) > 0 && !ok {
			unpinned = append(unpinned, dir+": Terraform providers are not locked")
			continue
		}
		for _, address := range addresses {
			if _, ok := locked[address]; !ok {
				unpinned = append(unpinned, address+" ("+path.Join(dir, terraformLockName)+" does not pin it)")
			}
		}
	}
	sort.Slice(providers, func(i, j int) bool {
		return providers[i].String()+providers[i].Source < providers[j].String()+providers[j].Source
	})
	sort.Strings(unpinned)
	return providers, unpinned, nil
}

// findTerraformCLI returns the terraform program each workflow installs. It
// must be an exact version: a range installs whatever is newest on the day.
func findTerraformCLI(files map[string]string) (cli []dep, unpinned []string) {
	for name, text := range files {
		if !strings.HasPrefix(name, ".github/workflows/") {
			continue
		}
		for _, m := range terraformCLIVersion.FindAllStringSubmatch(text, -1) {
			if !exactVersion.MatchString(m[1]) {
				unpinned = append(unpinned, "terraform_version: "+m[1]+" ("+name+")")
				continue
			}
			cli = append(cli, dep{Ecosystem: terraformCLIEcosystem, Name: terraformCLIRepo, Version: m[1], Source: name})
		}
	}
	sort.Slice(cli, func(i, j int) bool { return cli[i].String()+cli[i].Source < cli[j].String()+cli[j].Source })
	sort.Strings(unpinned)
	return cli, unpinned
}

// providerPublished returns when the registry published one provider version.
// The registry records the time; the provider's author cannot set it.
func (r *registries) providerPublished(ctx context.Context, base, name, version string) (time.Time, error) {
	var record struct {
		PublishedAt time.Time `json:"published_at"`
	}
	if err := r.getJSON(ctx, base+"/v1/providers/"+name+"/"+version, "application/json", &record); err != nil {
		return time.Time{}, err
	}
	if record.PublishedAt.IsZero() {
		return time.Time{}, fmt.Errorf("%s %s: the registry reports no publish time", name, version)
	}
	return record.PublishedAt, nil
}

// youngTerraform returns the providers and terraform programs published after
// cutoff: a provider by the registry's record, the program by its release.
func (r *registries) youngTerraform(ctx context.Context, registry, github string, deps []dep, cutoff, now time.Time) ([]finding, error) {
	type pin struct{ ecosystem, name, version string }
	seen := map[pin]bool{}
	var pins []pin
	for _, d := range deps {
		if p := (pin{d.Ecosystem, d.Name, d.Version}); !seen[p] {
			seen[p] = true
			pins = append(pins, p)
		}
	}
	results := parallel(pins, func(p pin) (time.Time, error) {
		if p.ecosystem == terraformCLIEcosystem {
			return r.releasePublished(ctx, github, p.name, "v"+p.version)
		}
		return r.providerPublished(ctx, registry, p.name, p.version)
	})
	published := map[pin]time.Time{}
	var errs []error
	for i, res := range results {
		if res.err != nil {
			errs = append(errs, res.err)
			continue
		}
		published[pins[i]] = res.value
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	var found []finding
	for _, d := range deps {
		if at := published[pin{d.Ecosystem, d.Name, d.Version}]; at.After(cutoff) {
			found = append(found, finding{dep: d, Detail: fmt.Sprintf("published %s, %s ago",
				at.Format(time.RFC3339), now.Sub(at).Round(time.Hour))})
		}
	}
	return found, nil
}
