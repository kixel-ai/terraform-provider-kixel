package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/go-plugin"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6/tf6server"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

// defaultEvalCommand reads a prompt on stdin and prints the reply. It loads no
// tools, settings, or instructions, so the model sees only the generated docs.
// Set KIXEL_EVAL_HCL_CMD to evaluate another model.
const defaultEvalCommand = `claude -p --model sonnet --safe-mode --tools "" --strict-mcp-config --disable-slash-commands --no-session-persistence --system-prompt "You write Terraform configuration."`

type evalCase struct {
	name string
	task string
	// base is applied before the reply and shown to the model.
	base string
	// reply is a known-good answer that keeps the verifier tested offline.
	reply string
	check func(*mockV1) error
}

var evalCases = []evalCase{
	{
		name: "topology",
		task: `Write one complete root module that provisions:
- a project named "Demo"
- anonymous subscribe access to the "live" and "demo" prefixes, and no anonymous publishing
- at most 10 live sessions per token and 100 per remote address
- an auth endpoint at https://auth.example.com/kixel with a 1 second timeout
- a generated ES256 signing key labeled "publishers"
- our own S3 bucket "example-recordings" in us-east-1 at https://s3.us-east-1.amazonaws.com, readable for playback
- a rule that records every broadcast under "live" as HLS into that bucket and keeps the recordings for 90 days
- a webhook at https://hooks.example.com/kixel for ready and failed recordings
Set up every credential so it can be rotated in place later.
The S3 key pair arrives in the input variables s3_access_key_id and s3_secret_access_key and must never reach state. Declare no other required variables.`,
		reply: evalForEach,
		check: func(m *mockV1) error {
			return errors.Join(checkEvalTopology(m), expect("secret rotations", m.rotations, 0))
		},
	},
	{
		name: "rotation",
		task: `Update the current configuration below to rotate three credentials without downtime and without replacing any resource:
- the webhook signing secret, signing with both secrets for one hour
- the auth endpoint signing secret, signing with both secrets for one hour
- the S3 key pair: the input variables already carry the new pair
Change nothing else. Reply with the complete updated configuration.`,
		base:  evalTopology,
		reply: strings.ReplaceAll(strings.ReplaceAll(evalTopology, `secret_rotation_version = "v1"`, "secret_rotation_version = \"v2\"\n  secret_rotation_overlap_seconds = 3600"), `credentials_version = "v1"`, `credentials_version = "v2"`),
		check: func(m *mockV1) error {
			errs := []error{
				checkEvalTopology(m),
				expect("secret rotations", m.rotations, 2),
			}
			for _, bucket := range m.buckets {
				errs = append(errs, expect("credentials updated at", bucket.CredentialsUpdatedAt, rotatedAt))
			}
			for _, call := range m.calls {
				if strings.HasPrefix(call.route, "DELETE ") {
					errs = append(errs, fmt.Errorf("rotation called %s", call.route))
				}
				if strings.HasSuffix(call.route, "/rotate") {
					errs = append(errs, expect(call.route, call.body, `{"overlapSeconds":3600}`))
				}
			}
			return errors.Join(errs...)
		},
	},
}

const evalTopology = `terraform {
  required_providers {
    kixel = {
      source  = "kixel-ai/kixel"
      version = "~> 0.1.0"
    }
  }
}

provider "kixel" {}

variable "s3_access_key_id" {
  type      = string
  sensitive = true
  ephemeral = true
}

variable "s3_secret_access_key" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "kixel_project" "demo" {
  name = "Demo"
}

resource "kixel_public_access" "demo" {
  project_id = kixel_project.demo.id
  subscribe  = ["live", "demo"]
}

resource "kixel_session_limits" "demo" {
  project_id = kixel_project.demo.id
  token      = 10
  remote     = 100
}

resource "kixel_auth_endpoint" "demo" {
  project_id              = kixel_project.demo.id
  url                     = "https://auth.example.com/kixel"
  timeout_ms              = 1000
  secret_rotation_version = "v1"
}

resource "kixel_signing_key" "publishers" {
  project_id = kixel_project.demo.id
  algorithm  = "ES256"
  label      = "publishers"
}

resource "kixel_bucket" "recordings" {
  project_id          = kixel_project.demo.id
  endpoint            = "https://s3.us-east-1.amazonaws.com"
  region              = "us-east-1"
  bucket              = "example-recordings"
  access_key_id       = var.s3_access_key_id
  secret_access_key   = var.s3_secret_access_key
  credentials_version = "v1"
  readable            = true
}

resource "kixel_recording_rule" "live" {
  project_id = kixel_project.demo.id
  prefix     = "live"
  hls = {
    bucket_id      = kixel_bucket.recordings.id
    retention_days = 90
  }
}

resource "kixel_webhook" "recordings" {
  project_id              = kixel_project.demo.id
  url                     = "https://hooks.example.com/kixel"
  events                  = ["recording.ready", "recording.failed"]
  secret_rotation_version = "v1"
}
`

// evalForEach is the topology as models often write it, ready for overlapping keys.
var evalForEach = strings.Replace(evalTopology, `resource "kixel_signing_key" "publishers" {`, "resource \"kixel_signing_key\" \"publishers\" {\n  for_each   = toset([\"v1\"])", 1)

// checkEvalTopology requires the server state the topology task asks for.
// The caller holds m.mu.
func checkEvalTopology(m *mockV1) error {
	var errs []error
	want := func(name string, got, want any) { errs = append(errs, expect(name, got, want)) }
	sorted := func(values []string) []string {
		values = slices.Clone(values)
		slices.Sort(values)
		return values
	}
	want("project name", m.project.Name, "Demo")
	want("publish", m.public.Publish, []string{})
	want("subscribe", sorted(m.public.Subscribe), []string{"demo", "live"})
	want("token limit", deref(m.limits.Token), 10)
	want("remote limit", deref(m.limits.Remote), 100)
	want("auth origin", deref(m.auth.Origin), "https://auth.example.com")
	want("auth timeout", deref(m.auth.TimeoutMs), 1000)
	want("auth endpoints created", m.authCreates, 1)
	want("signing keys", len(m.keys), 1)
	for _, key := range m.keys {
		want("key algorithm", key.Algorithm, "ES256")
		want("key label", key.Label, "publishers")
		want("key revoked", key.RevokedAt != nil, false)
	}
	want("buckets", len(m.buckets), 1)
	var bucketID string
	for _, bucket := range m.buckets {
		bucketID = bucket.ID
		want("bucket", bucket.Bucket, "example-recordings")
		want("bucket endpoint", bucket.Endpoint, "https://s3.us-east-1.amazonaws.com")
		want("bucket region", bucket.Region, "us-east-1")
		want("bucket readable", bucket.Readable, true)
	}
	want("recording rules", len(m.rules), 1)
	for _, rule := range m.rules {
		want("rule prefix", rule.Prefix, "live")
		want("rule format", rule.Format, "hls")
		want("rule bucket", deref(rule.BucketID), bucketID)
		want("rule retention", deref(rule.RetentionDays), 90)
		want("rule enabled", rule.Enabled, true)
	}
	want("webhook origin", m.hook.Origin, "https://hooks.example.com")
	want("webhook events", sorted(m.hook.Events), []string{"recording.failed", "recording.ready"})
	want("webhook enabled", m.hook.Enabled, true)
	return errors.Join(errs...)
}

func expect(name string, got, want any) error {
	if g, w := fmt.Sprintf("%v", got), fmt.Sprintf("%v", want); g != w {
		return fmt.Errorf("%s = %s, want %s", name, g, w)
	}
	return nil
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

var hclFence = regexp.MustCompile("(?ms)^```[ \t]*(\\w*)[ \t]*\r?\n(.*?)^```[ \t]*\r?$")

// extractHCL returns the reply's only fenced HCL block. Replies are asked for
// one block, so several are ambiguous rather than something to concatenate.
func extractHCL(reply string) (string, error) {
	var found []string
	for _, m := range hclFence.FindAllStringSubmatch(reply, -1) {
		if slices.Contains([]string{"hcl", "terraform", "tf"}, m[1]) {
			found = append(found, m[2])
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("reply has %d fenced HCL blocks, want 1", len(found))
	}
	return found[0], nil
}

// checkHCL refuses anything in a model-written root module that could run
// commands, read files, or reach another provider, backend, or module.
func checkHCL(source string) error {
	file, diags := hclsyntax.ParseConfig([]byte(source), "main.tf", hcl.InitialPos)
	if diags.HasErrors() {
		return diags
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return fmt.Errorf("unexpected HCL body %T", file.Body)
	}
	diags = hclsyntax.VisitAll(body, func(node hclsyntax.Node) hcl.Diagnostics {
		if call, ok := node.(*hclsyntax.FunctionCallExpr); ok && fileFunction.MatchString(call.Name) {
			return hcl.Diagnostics{{Severity: hcl.DiagError, Summary: call.Name + " is not allowed", Subject: call.NameRange.Ptr()}}
		}
		return nil
	})
	if diags.HasErrors() {
		return diags
	}
	for _, block := range body.Blocks {
		switch block.Type {
		case "terraform":
			if err := checkTerraformBlock(block.Body); err != nil {
				return err
			}
		case "provider":
			if !slices.Equal(block.Labels, []string{"kixel"}) {
				return fmt.Errorf("provider %q is not kixel", block.Labels)
			}
			if len(block.Body.Attributes)+len(block.Body.Blocks) > 0 {
				return errors.New("the provider must be configured through the environment alone")
			}
		case "resource", "data":
			if len(block.Labels) != 2 || !strings.HasPrefix(block.Labels[0], "kixel_") {
				return fmt.Errorf("%s %q is not a kixel type", block.Type, block.Labels)
			}
			for _, nested := range block.Body.Blocks {
				if nested.Type != "lifecycle" {
					return fmt.Errorf("%s block in %q is not allowed", nested.Type, block.Labels)
				}
			}
		case "variable", "output", "locals":
		default:
			return fmt.Errorf("%s block is not allowed", block.Type)
		}
	}
	return nil
}

var fileFunction = regexp.MustCompile(`(^|::)(file\w*|templatefile|pathexpand)$`)

func checkTerraformBlock(body *hclsyntax.Body) error {
	for _, nested := range body.Blocks {
		if nested.Type != "required_providers" {
			return fmt.Errorf("%s block in terraform is not allowed", nested.Type)
		}
		for name, attribute := range nested.Body.Attributes {
			value, diags := attribute.Expr.Value(nil)
			if diags.HasErrors() {
				return diags
			}
			if name != "kixel" || !value.Type().IsObjectType() || !value.Type().HasAttribute("source") ||
				value.GetAttr("source").GoString() != `cty.StringVal("kixel-ai/kixel")` {
				return fmt.Errorf("required provider %s is not kixel-ai/kixel", name)
			}
		}
	}
	return nil
}

// verifyHCL applies a module exactly as written against a fresh fake API,
// checks what it built, and requires an empty second plan.
func verifyHCL(t *testing.T, tc evalCase, source string) error {
	t.Helper()
	mock, server := newMockV1(t)
	// The name must come from the configuration rather than the fixture.
	mock.project.Name = ""
	run := evalCLI(t, server.URL+"/v1")

	if tc.base != "" {
		if err := run(tc.base, "old", "apply", "-auto-approve"); err != nil {
			return fmt.Errorf("base: %w", err)
		}
	}
	if err := checkHCL(source); err != nil {
		return err
	}
	if err := run(source, "new", "apply", "-auto-approve"); err != nil {
		return err
	}
	mock.mu.Lock()
	err := tc.check(mock)
	mock.mu.Unlock()
	if err != nil {
		return err
	}
	// Exit status 2 means the plan has changes.
	return run(source, "new", "plan", "-detailed-exitcode")
}

// evalProvider stands in for KIXEL_ENDPOINT and KIXEL_TOKEN, which parallel
// tests sharing one process cannot each set.
type evalProvider struct {
	*kixelProvider
	endpoint string
}

func (p *evalProvider) Configure(_ context.Context, _ provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	c, err := client.New(p.endpoint, "kixel_test", "terraform-provider-kixel/test")
	if err != nil {
		resp.Diagnostics.AddError("Invalid provider configuration", err.Error())
		return
	}
	resp.DataSourceData, resp.ResourceData = c, c
}

// evalCLI returns a function that runs one Terraform or OpenTofu command on a
// root module in a persistent directory. It drives the CLI directly because
// terraform-plugin-testing cannot read back valid modules that use for_each.
// The CLI attaches to an in-process provider under its real source address.
func evalCLI(t *testing.T, endpoint string) func(source, credential string, args ...string) error {
	t.Helper()
	binary := os.Getenv("TF_ACC_TERRAFORM_PATH")
	if binary == "" {
		var err error
		if binary, err = exec.LookPath("terraform"); err != nil {
			t.Fatal(err)
		}
	}
	host := os.Getenv("TF_ACC_PROVIDER_HOST")
	if host == "" {
		host = "registry.terraform.io"
	}
	name := host + "/kixel-ai/kixel"

	server := &evalProvider{&kixelProvider{version: "test"}, endpoint}
	ctx, cancel := context.WithCancel(context.Background())
	attach, closed := make(chan *plugin.ReattachConfig, 1), make(chan struct{})
	served := make(chan error, 1)
	go func() {
		served <- tf6server.Serve(name, func() tfprotov6.ProviderServer { return providerserver.NewProtocol6(server)() },
			tf6server.WithDebug(ctx, attach, closed), tf6server.WithLoggingSink(t), tf6server.WithoutLogStderrOverride())
	}()
	t.Cleanup(func() {
		cancel()
		<-closed
	})
	var attached *plugin.ReattachConfig
	select {
	case attached = <-attach:
	case err := <-served:
		t.Fatalf("provider server stopped: %v", err)
	}
	reattach, err := json.Marshal(map[string]any{name: map[string]any{
		"Protocol": string(attached.Protocol), "ProtocolVersion": attached.ProtocolVersion, "Pid": attached.Pid, "Test": true,
		"Addr": map[string]string{"Network": attached.Addr.Network(), "String": attached.Addr.String()},
	}})
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	return func(source, credential string, args ...string) error {
		if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(source), 0o600); err != nil {
			return err
		}
		for _, args := range [][]string{{"init", "-backend=false"}, args} {
			cmd := exec.CommandContext(t.Context(), binary, append(args, "-input=false", "-no-color")...)
			cmd.Dir = dir
			// Pass no other environment to a module that a model wrote.
			cmd.Env = []string{
				"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "CHECKPOINT_DISABLE=1",
				"TF_REATTACH_PROVIDERS=" + string(reattach),
				"TF_VAR_s3_access_key_id=" + credential + "-id", "TF_VAR_s3_secret_access_key=" + credential + "-secret",
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("%s: %w\n%s", args[0], err, out)
			}
		}
		return nil
	}
}

func evalPrompt(tc evalCase, docs string) string {
	prompt := "Use only the provider documentation below.\n\n" + docs + "\n\n# Task\n\n" + tc.task +
		"\n\nReply with exactly one fenced ```hcl block. The provider reads its token and endpoint from the environment, so leave them out of the configuration.\n"
	if tc.base != "" {
		prompt += "\n# Current configuration\n\n```hcl\n" + tc.base + "```\n"
	}
	return prompt
}

// generatedDocs is everything a cold-start model gets: llms.txt and docs/.
func generatedDocs() (string, error) {
	paths := []string{"../../llms.txt"}
	err := filepath.WalkDir("../../docs", func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			paths = append(paths, path)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "<file path=%q>\n%s\n</file>\n", strings.TrimPrefix(path, "../../"), data)
	}
	return b.String(), nil
}

// TestEvalHCL asks a model to write each configuration. It makes paid network
// calls, so it runs only through `just eval-hcl`.
func TestEvalHCL(t *testing.T) {
	if os.Getenv("KIXEL_EVAL_HCL") != "1" {
		t.Skip("set KIXEL_EVAL_HCL=1 or run `just eval-hcl` to call a model")
	}
	command := os.Getenv("KIXEL_EVAL_HCL_CMD")
	if command == "" {
		command = defaultEvalCommand
	}
	docs, err := generatedDocs()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range evalCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", "-c", command)
			// Run outside the checkout so the model's CLI finds no other context.
			cmd.Dir = t.TempDir()
			cmd.Stdin = strings.NewReader(evalPrompt(tc, docs))
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			reply, err := cmd.Output()
			if err != nil {
				t.Fatalf("model command: %v\n%s%s", err, reply, stderr.Bytes())
			}
			t.Logf("reply:\n%s", reply)
			source, err := extractHCL(string(reply))
			if err != nil {
				t.Fatal(err)
			}
			if err := verifyHCL(t, tc, source); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Run every case's known-good reply through the same pipeline offline.
func TestEvalHCLFixtures(t *testing.T) {
	t.Parallel()
	for _, tc := range evalCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			source, err := extractHCL("Here it is:\n\n```hcl\n" + tc.reply + "```\n\nRun `terraform apply`.\n")
			if err != nil {
				t.Fatal(err)
			}
			if err := verifyHCL(t, tc, source); err != nil {
				t.Error(err)
			}

			// The checks must reject a project the reply never configured.
			mock, _ := newMockV1(t)
			if tc.check(mock) == nil {
				t.Error("check accepts an empty project")
			}
		})
	}
}

// The verifier must fail replies that a model could plausibly get wrong.
func TestEvalHCLRejects(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, old, new, want string }{
		{"unknown attribute", `label      = "publishers"`, `description = "publishers"`, "Unsupported argument"},
		{"undeclared variable value", `name = "Demo"`, "name = var.name\n}\nvariable \"name\" {\n  type = string", "No value for required variable"},
		{"wrong result", "remote     = 100", "remote     = 50", "remote limit = 50, want 100"},
		{"perpetual diff", `value = "stable"`, "value = timestamp()", "plan: exit status 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			source := strings.Replace(evalTopology+"output \"marker\" {\n  value = \"stable\"\n}\n", tc.old, tc.new, 1)
			err := verifyHCL(t, evalCases[0], source)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("verifyHCL = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestEvalPrompt(t *testing.T) {
	docs, err := generatedDocs()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"llms.txt", "docs/index.md", "docs/resources/bucket.md", "docs/data-sources/project.md"} {
		if !strings.Contains(docs, fmt.Sprintf("<file path=%q>", path)) {
			t.Errorf("docs omit %s", path)
		}
	}
	for _, tc := range evalCases {
		prompt := evalPrompt(tc, docs)
		if !strings.Contains(prompt, tc.task) || !strings.Contains(prompt, tc.base) || strings.Contains(prompt, tc.reply) {
			t.Errorf("%s: prompt must hold the task and base without the known-good reply", tc.name)
		}
	}
}

func TestExtractHCL(t *testing.T) {
	for _, tc := range []struct{ name, reply, want string }{
		{"hcl", "text\n```hcl\na = 1\n```\n", "a = 1\n"},
		{"terraform CRLF", "```terraform\r\na = 1\r\n```\r\n", "a = 1\r\n"},
		{"other language", "```sh\nterraform apply\n```\n```tf\na = 1\n```", "a = 1\n"},
		{"none", "a = 1", ""},
		{"unterminated", "```hcl\na = 1\n", ""},
		{"several", "```hcl\na = 1\n```\n```hcl\nb = 1\n```\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := extractHCL(tc.reply)
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Errorf("extractHCL = %q, %v", got, err)
			}
		})
	}
}

func TestCheckHCL(t *testing.T) {
	for _, source := range []string{"", evalTopology, evalForEach} {
		if err := checkHCL(source); err != nil {
			t.Error(err)
		}
	}
	for name, source := range map[string]string{
		"syntax":            `resource "kixel_project" {`,
		"other resource":    `resource "terraform_data" "x" {}`,
		"other data":        `data "external" "x" {}`,
		"provisioner":       "resource \"kixel_project\" \"x\" {\n provisioner \"local-exec\" {}\n}",
		"module":            `module "x" {}`,
		"other provider":    `provider "aws" {}`,
		"provider endpoint": "provider \"kixel\" {\n endpoint = \"https://api.kixel.ai/v1\"\n}",
		"backend":           "terraform {\n backend \"http\" {}\n}",
		"wrong source":      "terraform {\n required_providers {\n kixel = { source = \"hashicorp/kixel\" }\n }\n}",
		"extra provider":    "terraform {\n required_providers {\n aws = { source = \"hashicorp/aws\" }\n }\n}",
		"file":              "output \"x\" {\n value = file(\"/etc/passwd\")\n}",
	} {
		t.Run(name, func(t *testing.T) {
			if err := checkHCL(source); err == nil {
				t.Error("accepted")
			}
		})
	}
}
