package client

import "strings"

// The /v1 shapes this provider reads, from https://doc.moq.pro/api.json.
// Unknown response fields are ignored, so additive API changes are safe.

type Public struct {
	V         int      `json:"v"`
	Publish   []string `json:"publish,omitempty"`
	Subscribe []string `json:"subscribe,omitempty"`
}

// V1 returns the patterns in version 1 form. A legacy prefix `foo` is the
// subtree `foo/**` and an empty prefix is `**`, the API's own migration.
func (p *Public) V1() *Public {
	if p == nil || p.V == 1 {
		return p
	}
	migrate := func(prefixes []string) []string {
		var out []string
		for _, prefix := range prefixes {
			prefix = strings.TrimRight(prefix, "/")
			if prefix == "" {
				out = append(out, "**")
			} else {
				out = append(out, prefix+"/**")
			}
		}
		return out
	}
	return &Public{V: 1, Publish: migrate(p.Publish), Subscribe: migrate(p.Subscribe)}
}

type Project struct {
	ID         string  `json:"id"`
	Name       *string `json:"name"`
	Domain     *string `json:"domain"`
	DomainRole string  `json:"domainRole"`
	CreatedAt  string  `json:"createdAt"`
	Role       string  `json:"role"`
	Public     *Public `json:"public"`
}

type SpendCap struct {
	SpendCapMicros *int64 `json:"spendCapMicros"`
}

type KeyScope struct {
	Root      string   `json:"root"`
	Publish   []string `json:"publish"`
	Subscribe []string `json:"subscribe"`
}

type Key struct {
	ID         string    `json:"id"`
	Algorithm  string    `json:"algorithm"`
	KeyType    string    `json:"keyType"`
	Label      *string   `json:"label"`
	DisabledAt *string   `json:"disabledAt"`
	CreatedAt  string    `json:"createdAt"`
	Scope      *KeyScope `json:"scope"`
	PrivateKey string    `json:"privateKey"`
}

type PrivateKey struct {
	PrivateKey string `json:"privateKey"`
}

type Bucket struct {
	ID                   string `json:"id"`
	Endpoint             string `json:"endpoint"`
	Bucket               string `json:"bucket"`
	Region               string `json:"region"`
	Prefix               string `json:"prefix"`
	Readable             bool   `json:"readable"`
	CredentialsUpdatedAt string `json:"credentialsUpdatedAt"`
	CreatedAt            string `json:"createdAt"`
	UpdatedAt            string `json:"updatedAt"`
}

type RecordingRule struct {
	ID            string            `json:"id"`
	Prefix        string            `json:"prefix"`
	Format        string            `json:"format"`
	BucketID      *string           `json:"bucketId"`
	RetentionDays *int64            `json:"retentionDays"`
	Transcribe    bool              `json:"transcribe"`
	Enabled       bool              `json:"enabled"`
	Refusal       *RecordingRefusal `json:"refusal"`
	CreatedAt     string            `json:"createdAt"`
	UpdatedAt     string            `json:"updatedAt"`
}

type RecordingRefusal struct {
	Reason string `json:"reason"`
	By     string `json:"by"`
	Since  string `json:"since"`
}

type SyncTarget struct {
	ID                string   `json:"id"`
	Kind              string   `json:"kind"`
	Label             string   `json:"label"`
	PublishPrefixes   []string `json:"publishPrefixes"`
	PublishConfigured bool     `json:"publishConfigured"`
	PublishOrigin     *string  `json:"publishOrigin"`
	CreatedAt         string   `json:"createdAt"`
	UpdatedAt         string   `json:"updatedAt"`
}

type Webhook struct {
	ID      string   `json:"id"`
	URL     string   `json:"url"`
	Events  []string `json:"events"`
	Prefix  *string  `json:"prefix"`
	Format  string   `json:"format"`
	Enabled bool     `json:"enabled"`
	// Secret is returned only by the create, and by its idempotent replay.
	Secret string `json:"secret"`
}

type Recording struct {
	ID               string  `json:"id"`
	Path             string  `json:"path"`
	Format           string  `json:"format"`
	Status           string  `json:"status"`
	TranscriptStatus *string `json:"transcriptStatus"`
	RuleID           *string `json:"ruleId"`
	BucketID         *string `json:"bucketId"`
	ObjectPrefix     *string `json:"objectPrefix"`
	DurationMs       *int64  `json:"durationMs"`
	StorageBytes     int64   `json:"storageBytes"`
	StartedAt        string  `json:"startedAt"`
	EndedAt          *string `json:"endedAt"`
	ExpiresAt        *string `json:"expiresAt"`
}

type Usage struct {
	Granularity string      `json:"granularity"`
	From        string      `json:"from"`
	To          string      `json:"to"`
	Items       []UsageItem `json:"items"`
	NextCursor  *string     `json:"nextCursor"`
}

type UsageItem struct {
	Start              string  `json:"start"`
	Project            *string `json:"project"`
	Meter              string  `json:"meter"`
	Tier               *string `json:"tier"`
	Quantity           string  `json:"quantity"`
	CostMicros         int64   `json:"costMicros"`
	EligibleQuantity   *string `json:"eligibleQuantity"`
	EligibleCostMicros *int64  `json:"eligibleCostMicros"`
}

type DeletingRecordings struct {
	Status  string `json:"status"`
	Pending int64  `json:"pending"`
	More    bool   `json:"more"`
}
