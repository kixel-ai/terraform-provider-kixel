package client

// The /v1 shapes this provider reads, from https://doc.moq.pro/api.json.
// Unknown response fields are ignored, so additive API changes are safe.

type Project struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Org       string `json:"org"`
	Role      string `json:"role"`
	CreatedAt string `json:"createdAt"`
}

type PublicAccess struct {
	Publish   []string `json:"publish"`
	Subscribe []string `json:"subscribe"`
}

type SessionLimits struct {
	Token  *int64 `json:"token"`
	Remote *int64 `json:"remote"`
}

type AuthEndpoint struct {
	Origin                  *string `json:"origin"`
	TimeoutMs               *int64  `json:"timeoutMs"`
	PreviousSecretExpiresAt *string `json:"previousSecretExpiresAt"`
	Secret                  string  `json:"secret"`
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
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region"`
	Bucket      string `json:"bucket"`
	Destination string `json:"destination"`
	Delivery    bool   `json:"delivery"`
}

type RecordingRule struct {
	ID            string   `json:"id"`
	Label         *string  `json:"label"`
	Patterns      []string `json:"patterns"`
	VodEnabled    bool     `json:"vodEnabled"`
	RetentionDays int64    `json:"retentionDays"`
	BucketID      *string  `json:"bucketId"`
	Bucket        *Bucket  `json:"bucket"`
	Deleting      bool     `json:"deleting"`
	UploadRefusal *string  `json:"uploadRefusal"`
	CreatedAt     string   `json:"createdAt"`
	UpdatedAt     string   `json:"updatedAt"`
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
	ID            string  `json:"id"`
	BroadcastPath string  `json:"broadcastPath"`
	Status        string  `json:"status"`
	StartedAt     string  `json:"startedAt"`
	EndedAt       *string `json:"endedAt"`
	PlaylistURL   *string `json:"playlistUrl"`
	Bytes         float64 `json:"bytes"`
	DurationMs    float64 `json:"durationMs"`
	Deleting      bool    `json:"deleting"`
}

// Usage holds the billable quantities of one period. Optional quantities are
// zero when absent, as the API documents for older history.
type Usage struct {
	PeriodStart          string  `json:"periodStart"`
	PeriodEnd            string  `json:"periodEnd"`
	EgressExternalBytes  float64 `json:"egressExternalBytes"`
	IngressBytes         float64 `json:"ingressBytes"`
	StoredGbSeconds      float64 `json:"storedGbSeconds"`
	VodRecordingBytes    float64 `json:"vodRecordingBytes"`
	VodEgressBytes       float64 `json:"vodEgressBytes"`
	Transcode480Seconds  float64 `json:"transcode480Seconds"`
	Transcode720Seconds  float64 `json:"transcode720Seconds"`
	Transcode1080Seconds float64 `json:"transcode1080Seconds"`
	AgentSeconds         float64 `json:"agentSeconds"`
	CostMicros           float64 `json:"costMicros"`
	Partial              bool    `json:"partial"`
}
