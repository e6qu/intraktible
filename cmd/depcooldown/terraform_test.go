// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testVersionsTF = `terraform {
  required_version = ">= 1.6"

  required_providers {
    aws = {
      source                = "hashicorp/aws"
      version               = ">= 5.60" # a brace in a comment } changes nothing
      configuration_aliases = [aws.us_east_1]
    }
    random = {
      source  = "registry.terraform.io/hashicorp/random"
      version = ">= 3.5"
    }
  }
}
`

func testLock(providers ...string) string {
	var b strings.Builder
	b.WriteString("# This file is maintained automatically by \"terraform init\".\n")
	for _, p := range providers {
		name, version, _ := strings.Cut(p, "@")
		fmt.Fprintf(&b, "\nprovider %q {\n  version     = %q\n  constraints = \">= 1.0.0\"\n  hashes = [\n    \"h1:abc=\",\n    \"zh:0123\",\n  ]\n}\n", name, version)
	}
	return b.String()
}

func TestFindTerraformReadsEveryLockedProvider(t *testing.T) {
	lock := testLock("registry.terraform.io/hashicorp/aws@6.75.0", "registry.terraform.io/hashicorp/random@3.9.1")
	providers, unpinned, err := findTerraform(map[string]string{
		"deploy/a/versions.tf":         testVersionsTF,
		"deploy/a/main.tf":             "resource \"aws_s3_bucket\" \"b\" {}\n",
		"deploy/a/.terraform.lock.hcl": lock,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(unpinned) != 0 {
		t.Fatalf("unpinned = %q", unpinned)
	}
	if len(providers) != 2 || providers[0].String() != "Terraform hashicorp/aws@6.75.0" ||
		providers[1].String() != "Terraform hashicorp/random@3.9.1" ||
		providers[0].Source != "deploy/a/.terraform.lock.hcl" {
		t.Fatalf("providers = %+v", providers)
	}
}

func TestFindTerraformRequiresALockNamingEveryProvider(t *testing.T) {
	_, unpinned, err := findTerraform(map[string]string{
		"deploy/unlocked/versions.tf":        testVersionsTF,
		"deploy/partial/versions.tf":         testVersionsTF,
		"deploy/partial/.terraform.lock.hcl": testLock("registry.terraform.io/hashicorp/aws@6.75.0"),
		"deploy/no-providers/main.tf":        "locals {\n  a = 1\n}\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"deploy/unlocked: Terraform providers are not locked",
		"registry.terraform.io/hashicorp/random (deploy/partial/.terraform.lock.hcl does not pin it)",
	}
	if strings.Join(unpinned, "|") != strings.Join(want, "|") {
		t.Fatalf("unpinned = %q, want %q", unpinned, want)
	}
}

func TestFindTerraformRefusesWhatItCannotCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"a provider without a source": {
			map[string]string{"a/versions.tf": "terraform {\n  required_providers {\n    aws = {\n      version = \">= 5\"\n    }\n  }\n}\n"},
			`provider "aws" is required without a source`,
		},
		"a legacy version-only entry": {
			map[string]string{"a/versions.tf": "terraform {\n  required_providers {\n    aws = \">= 5\"\n  }\n}\n"},
			`provider "aws" is required without a source`,
		},
		"another registry": {
			map[string]string{"a/.terraform.lock.hcl": testLock("registry.example.test/corp/internal@1.0.0")},
			"is not from registry.terraform.io",
		},
		"a lock entry without checksums": {
			map[string]string{"a/.terraform.lock.hcl": "provider \"registry.terraform.io/hashicorp/aws\" {\n  version = \"6.75.0\"\n}\n"},
			"locked without a version and package checksums",
		},
		"an unterminated block": {
			map[string]string{"a/versions.tf": "terraform {\n  required_providers {\n    aws = {\n"},
			"unterminated block",
		},
	} {
		if _, _, err := findTerraform(tc.files); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestFindTerraformCLIRequiresAnExactVersion(t *testing.T) {
	cli, unpinned := findTerraformCLI(map[string]string{
		".github/workflows/ci.yml":      "        with:\n          terraform_version: 1.17.3\n",
		".github/workflows/release.yml": "        with:\n          terraform_version: \"~1.17\"\n",
		"scripts/not-a-workflow.sh":     "terraform_version: latest\n",
	})
	if len(cli) != 1 || cli[0].String() != "Terraform CLI hashicorp/terraform@1.17.3" {
		t.Fatalf("cli = %+v", cli)
	}
	if len(unpinned) != 1 || unpinned[0] != "terraform_version: ~1.17 (.github/workflows/release.yml)" {
		t.Fatalf("unpinned = %q", unpinned)
	}
}

func TestYoungTerraform(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-72 * time.Hour)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, ok := map[string]string{
			"/v1/providers/hashicorp/aws/6.75.0":               `{"published_at":"2026-12-03T20:04:31Z"}`,
			"/v1/providers/hashicorp/aws/6.76.0":               `{"published_at":"2026-12-29T12:00:00Z"}`,
			"/v1/providers/hashicorp/undated/1.0.0":            `{}`,
			"/repos/hashicorp/terraform/releases/tags/v1.17.3": `{"published_at":"2026-12-30T00:00:00Z"}`,
		}[req.URL.Path]
		if !ok {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	provider := func(name, version string) dep {
		return dep{Ecosystem: terraformEcosystem, Name: "hashicorp/" + name, Version: version, Source: "a/.terraform.lock.hcl"}
	}
	cli := dep{Ecosystem: terraformCLIEcosystem, Name: terraformCLIRepo, Version: "1.17.3", Source: "ci.yml"}

	found, err := testRegistries().youngTerraform(context.Background(), srv.URL, srv.URL,
		[]dep{provider("aws", "6.75.0"), provider("aws", "6.76.0"), cli}, cutoff, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 2 || found[0].Version != "6.76.0" || !strings.Contains(found[0].Detail, "24h0m0s ago") ||
		found[1].Ecosystem != terraformCLIEcosystem {
		t.Fatalf("young = %+v, want aws 6.76.0 and the terraform program", found)
	}

	for name, want := range map[string]string{"undated/1.0.0": "reports no publish time", "missing/1.0.0": "HTTP 404"} {
		kind, version, _ := strings.Cut(name, "/")
		_, err := testRegistries().youngTerraform(context.Background(), srv.URL, srv.URL, []dep{provider(kind, version)}, cutoff, now)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", name, err, want)
		}
	}
}

func TestATerraformOverrideIsCheckedAgainstTheProvidersGoModule(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		id := strings.TrimPrefix(req.URL.Path, "/v1/vulns/")
		module := map[string]string{
			"GHSA-prov-0000-0000": "github.com/hashicorp/terraform-provider-aws",
			"GHSA-prog-0000-0000": "github.com/hashicorp/terraform",
		}[id]
		_, _ = fmt.Fprintf(w, `{"id":%q,"database_specific":{"severity":"HIGH"},"affected":[
			{"package":{"ecosystem":"Go","name":%q},"ranges":[{"events":[{"fixed":"6.76.0"}]}]}]}`, id, module)
	}))
	defer srv.Close()
	provider := override{Ecosystem: terraformEcosystem, Name: "hashicorp/aws", Version: "6.76.0", Advisory: "GHSA-prov-0000-0000", Reason: "r"}
	if err := testRegistries().verifyOverride(context.Background(), srv.URL, provider); err != nil {
		t.Fatalf("provider override refused: %v", err)
	}
	other := provider
	other.Name = "hashicorp/random"
	if err := testRegistries().verifyOverride(context.Background(), srv.URL, other); err == nil {
		t.Fatal("an advisory for the aws provider lifted the cooldown for another provider")
	}
	program := override{Ecosystem: terraformCLIEcosystem, Name: terraformCLIRepo, Version: "6.76.0", Advisory: "GHSA-prog-0000-0000", Reason: "r"}
	if err := testRegistries().verifyOverride(context.Background(), srv.URL, program); err != nil {
		t.Fatalf("program override refused: %v", err)
	}
}
