package provider

import (
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// The API writes a probe object, and reads it back when readable, whenever a
// bucket is created, moved to another prefix, made readable, or given new keys.
// It dials only public HTTPS hosts, so this needs a real S3-compatible bucket
// and two key pairs that can read and write it.
var accBucketEnv = []string{
	"KIXEL_ACC_BUCKET_ENDPOINT",
	"KIXEL_ACC_BUCKET_NAME",
	"KIXEL_ACC_BUCKET_REGION",
	"KIXEL_ACC_BUCKET_ACCESS_KEY_ID",
	"KIXEL_ACC_BUCKET_SECRET_ACCESS_KEY",
	"KIXEL_ACC_BUCKET_ROTATED_ACCESS_KEY_ID",
	"KIXEL_ACC_BUCKET_ROTATED_SECRET_ACCESS_KEY",
}

func TestAccBucket(t *testing.T) {
	const (
		bucketAddr = "kixel_bucket.test"
		ruleAddr   = "kixel_recording_rule.test"
		archive    = "archive = { retention_days = 7 }"
		hls        = "hls = { bucket_id = kixel_bucket.test.id, retention_days = 30 }"
	)
	project := testProjectName()
	// Each prefix has one probe object, so concurrent runs must not share one.
	created, moved := project+"/", project+"/moved/"
	hcl := func(version, prefix string, readable bool, destination string) string {
		return fmt.Sprintf(`
variable "access_key_id" {
  type      = string
  ephemeral = true
}

variable "secret_access_key" {
  type      = string
  ephemeral = true
}

resource "kixel_project" "test" {
  name = %q
}

resource "kixel_bucket" "test" {
  project_id          = kixel_project.test.id
  endpoint            = %q
  bucket              = %q
  region              = %q
  prefix              = %q
  readable            = %t
  access_key_id       = var.access_key_id
  secret_access_key   = var.secret_access_key
  credentials_version = %q
}

resource "kixel_recording_rule" "test" {
  project_id    = kixel_project.test.id
  prefix        = "live"
  force_destroy = true
  %s
}
`, project, os.Getenv("KIXEL_ACC_BUCKET_ENDPOINT"), os.Getenv("KIXEL_ACC_BUCKET_NAME"), os.Getenv("KIXEL_ACC_BUCKET_REGION"),
			prefix, readable, version, destination)
	}
	// Variables, not HCL, so a failing step cannot print the keys.
	keys := func(rotated string) config.Variables {
		return config.Variables{
			"access_key_id":     config.StringVariable(os.Getenv("KIXEL_ACC_BUCKET_" + rotated + "ACCESS_KEY_ID")),
			"secret_access_key": config.StringVariable(os.Getenv("KIXEL_ACC_BUCKET_" + rotated + "SECRET_ACCESS_KEY")),
		}
	}
	initial, rotated := keys(""), keys("ROTATED_")
	updateBoth := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(bucketAddr, plancheck.ResourceActionUpdate),
		plancheck.ExpectResourceAction(ruleAddr, plancheck.ResourceActionUpdate),
	}}
	verifyImport := func(vars config.Variables, address, withheld string) resource.TestStep {
		return resource.TestStep{
			ResourceName:            address,
			ConfigVariables:         vars,
			ImportState:             true,
			ImportStateIdFunc:       importID(address),
			ImportStateVerify:       true,
			ImportStateVerifyIgnore: []string{withheld},
		}
	}

	var bucketID, ruleID, credentialsUpdatedAt string
	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			preCheck(t)
			for _, name := range accBucketEnv {
				if os.Getenv(name) == "" {
					t.Fatalf("%s must be set. TestAccBucket needs an S3-compatible bucket and two key pairs (see README.md).", name)
				}
			}
		},
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config:          hcl("v1", created, false, hls),
				ConfigVariables: initial,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(bucketAddr, "prefix", created),
					resource.TestCheckResourceAttr(bucketAddr, "readable", "false"),
					resource.TestCheckNoResourceAttr(bucketAddr, "access_key_id"),
					resource.TestCheckNoResourceAttr(bucketAddr, "secret_access_key"),
					resource.TestCheckResourceAttrPair(ruleAddr, "hls.bucket_id", bucketAddr, "id"),
					resource.TestCheckResourceAttr(ruleAddr, "hls.retention_days", "30"),
					resource.TestCheckNoResourceAttr(ruleAddr, "archive.retention_days"),
					capture(bucketAddr, "id", &bucketID),
					capture(ruleAddr, "id", &ruleID),
					capture(bucketAddr, "credentials_updated_at", &credentialsUpdatedAt),
				),
			},
			verifyImport(initial, bucketAddr, "credentials_version"),
			verifyImport(initial, ruleAddr, "force_destroy"),
			{
				Config:           hcl("v1", moved, true, archive),
				ConfigVariables:  initial,
				ConfigPlanChecks: updateBoth,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(bucketAddr, "prefix", moved),
					resource.TestCheckResourceAttr(bucketAddr, "readable", "true"),
					resource.TestCheckResourceAttrPtr(bucketAddr, "credentials_updated_at", &credentialsUpdatedAt),
					resource.TestCheckResourceAttrPtr(ruleAddr, "id", &ruleID),
					resource.TestCheckResourceAttr(ruleAddr, "archive.retention_days", "7"),
					resource.TestCheckNoResourceAttr(ruleAddr, "hls.bucket_id"),
				),
			},
			verifyImport(initial, ruleAddr, "force_destroy"),
			{
				// Ends on hls, so destroy must remove the rule before its bucket.
				Config:           hcl("v2", moved, true, hls),
				ConfigVariables:  rotated,
				ConfigPlanChecks: updateBoth,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr(bucketAddr, "id", &bucketID),
					resource.TestCheckResourceAttr(bucketAddr, "credentials_version", "v2"),
					resource.TestCheckResourceAttrWith(bucketAddr, "credentials_updated_at", func(v string) error {
						if v == credentialsUpdatedAt {
							return fmt.Errorf("credentials_updated_at did not change during rotation")
						}
						return nil
					}),
					resource.TestCheckResourceAttrPtr(ruleAddr, "id", &ruleID),
					resource.TestCheckResourceAttrPair(ruleAddr, "hls.bucket_id", bucketAddr, "id"),
					resource.TestCheckResourceAttr(ruleAddr, "force_destroy", "true"),
				),
			},
			verifyImport(rotated, bucketAddr, "credentials_version"),
		},
	})
}

func capture(address, attribute string, into *string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(address, attribute, func(v string) error {
		*into = v
		return nil
	})
}
