package provider_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// otherProviderBlocks matches resources of the hashicorp/local provider, which an example may use to write a file.
// Validate would need `terraform init` and the registry to load that provider, so those blocks are dropped before
// validating: the gpupaas parts of the example are still checked.
var otherProviderBlocks = regexp.MustCompile(`(?s)resource "local_[a-z_]+" "[^"]+" \{.*?\n\}\n`)

// TestExamplesValidate runs `terraform validate` on every file of examples/ against the built provider.
// It needs no platform: validate checks the configuration against the schema, so a missing required
// attribute, an attribute the schema no longer has, a wrong type or an undeclared variable fails the test.
// The examples are what the generated docs show, so a broken example is a broken page.
//
// Run with TF_ACC=1 (make testacc, or make validate-examples).
func TestExamplesValidate(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 to validate the examples with the terraform binary")
	}
	tf := os.Getenv("TF_ACC_TERRAFORM_PATH")
	if tf == "" {
		p, err := exec.LookPath("terraform")
		if err != nil {
			t.Skip("no terraform binary: set TF_ACC_TERRAFORM_PATH")
		}
		tf = p
	}

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	// One provider build for all examples, found by the dev_overrides of a throwaway CLI config.
	binDir := t.TempDir()
	build := exec.Command("go", "build", "-o", filepath.Join(binDir, "terraform-provider-gpupaas"), ".")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	cliConfig := filepath.Join(t.TempDir(), "terraformrc")
	rc := fmt.Sprintf("provider_installation {\n  dev_overrides {\n    \"gpupaas-ai/gpupaas\" = %q\n  }\n  direct {}\n}\n", binDir)
	if err := os.WriteFile(cliConfig, []byte(rc), 0o600); err != nil {
		t.Fatal(err)
	}

	var files []string
	for _, pattern := range []string{
		"examples/provider/*.tf",
		"examples/resources/*/*.tf",
		"examples/data-sources/*/*.tf",
		"examples/vm-with-workspace/*.tf",
	} {
		m, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	sort.Strings(files)
	if len(files) < 30 {
		t.Fatalf("found %d example files under %s: the glob is wrong", len(files), root)
	}

	// The README's Quick Start is the first configuration a user copies.
	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	quick := regexp.MustCompile("(?s)## Quick Start\\s+```terraform\\n(.*?)```").FindSubmatch(readme)
	if quick == nil {
		t.Fatal("README.md has no terraform block under Quick Start")
	}

	type example struct {
		name string
		src  func() ([]byte, error)
	}
	var examples []example
	for _, file := range files {
		rel, _ := filepath.Rel(root, file)
		file := file
		examples = append(examples, example{rel, func() ([]byte, error) { return os.ReadFile(file) }})
	}
	examples = append(examples, example{"README.md#quick-start", func() ([]byte, error) { return quick[1], nil }})

	for _, ex := range examples {
		rel := ex.name
		t.Run(rel, func(t *testing.T) {
			src, err := ex.src()
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			src = otherProviderBlocks.ReplaceAll(src, nil)
			if err := os.WriteFile(filepath.Join(dir, "main.tf"), src, 0o600); err != nil {
				t.Fatal(err)
			}
			// A resource or data source example names no provider source; a user has one required_providers
			// block per configuration. The provider example brings its own.
			if !strings.Contains(string(src), "required_providers") {
				versions := "terraform {\n  required_providers {\n    gpupaas = {\n      source = \"gpupaas-ai/gpupaas\"\n    }\n  }\n}\n"
				if err := os.WriteFile(filepath.Join(dir, "versions.tf"), []byte(versions), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(tf, "validate", "-no-color")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "TF_CLI_CONFIG_FILE="+cliConfig, "TF_IN_AUTOMATION=1", "CHECKPOINT_DISABLE=1")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("terraform validate failed for %s:\n%s", rel, out)
			}
		})
	}
}
