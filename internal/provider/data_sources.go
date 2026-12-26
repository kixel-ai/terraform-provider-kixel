package provider

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

// kixel_project

type projectDataSource struct {
	client *client.Client
}

type projectDataModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Public         types.Object `tfsdk:"public"`
	DomainAccess   types.Bool   `tfsdk:"domain_access"`
	DomainRole     types.String `tfsdk:"domain_role"`
	Domain         types.String `tfsdk:"domain"`
	SpendCapMicros types.Int64  `tfsdk:"spend_cap_micros"`
	CreatedAt      types.String `tfsdk:"created_at"`
	Role           types.String `tfsdk:"role"`
}

func newProjectDataSource() datasource.DataSource {
	return &projectDataSource{}
}

func (d *projectDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (d *projectDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	patterns := func(description string) schema.SetAttribute {
		return schema.SetAttribute{MarkdownDescription: description, ElementType: types.StringType, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads a project the token can reach.",
		Attributes: map[string]schema.Attribute{
			"id":   schema.StringAttribute{MarkdownDescription: "The project's immutable ID.", Required: true},
			"name": schema.StringAttribute{MarkdownDescription: "Vanity name, or null.", Computed: true},
			"public": schema.SingleNestedAttribute{
				MarkdownDescription: "Anonymous access patterns, or null for none.",
				Computed:            true,
				Attributes: map[string]schema.Attribute{
					"publish":   patterns("Patterns anyone may publish to."),
					"subscribe": patterns("Patterns anyone may subscribe to."),
				},
			},
			"domain_access":    schema.BoolAttribute{MarkdownDescription: "Whether a verified email domain is admitted.", Computed: true},
			"domain_role":      schema.StringAttribute{MarkdownDescription: "Role granted to domain members.", Computed: true},
			"domain":           schema.StringAttribute{MarkdownDescription: "The admitted email domain, or null.", Computed: true},
			"spend_cap_micros": schema.Int64Attribute{MarkdownDescription: "Monthly spending cap in micro-USD, or null for none.", Computed: true},
			"created_at":       schema.StringAttribute{MarkdownDescription: "Creation time, RFC 3339.", Computed: true},
			"role":             schema.StringAttribute{MarkdownDescription: "The token owner's role on the project.", Computed: true},
		},
	}
}

func (d *projectDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *projectDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m projectDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pid := m.ID.ValueString()
	var project client.Project
	if err := d.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(pid), Out: &project}); err != nil {
		resp.Diagnostics.AddError("Reading project", err.Error())
		return
	}
	var spend client.SpendCap
	if err := d.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(pid, "spend-cap"), Out: &spend}); err != nil {
		resp.Diagnostics.AddError("Reading spend cap", err.Error())
		return
	}
	m.Name = optionalString(project.Name)
	m.Public = publicValue(project.Public)
	m.DomainAccess = types.BoolValue(project.Domain != nil)
	m.DomainRole = types.StringValue(project.DomainRole)
	m.Domain = optionalString(project.Domain)
	m.CreatedAt = types.StringValue(project.CreatedAt)
	m.Role = types.StringValue(project.Role)
	m.SpendCapMicros = types.Int64Null()
	if spend.SpendCapMicros != nil {
		m.SpendCapMicros = types.Int64Value(*spend.SpendCapMicros)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// kixel_usage

type usageDataSource struct{ client *client.Client }

type usageDataModel struct {
	ProjectID   types.String `tfsdk:"project_id"`
	Granularity types.String `tfsdk:"granularity"`
	From        types.String `tfsdk:"from"`
	To          types.String `tfsdk:"to"`
	Meter       types.String `tfsdk:"meter"`
	Tier        types.String `tfsdk:"tier"`
	Items       []usageItem  `tfsdk:"items"`
}

type usageItem struct {
	Start              types.String `tfsdk:"start"`
	Project            types.String `tfsdk:"project"`
	Meter              types.String `tfsdk:"meter"`
	Tier               types.String `tfsdk:"tier"`
	Quantity           types.String `tfsdk:"quantity"`
	CostMicros         types.Int64  `tfsdk:"cost_micros"`
	EligibleQuantity   types.String `tfsdk:"eligible_quantity"`
	EligibleCostMicros types.Int64  `tfsdk:"eligible_cost_micros"`
}

func newUsageDataSource() datasource.DataSource { return &usageDataSource{} }
func (d *usageDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_usage"
}
func (d *usageDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *usageDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	rfc3339 := rfc3339Validator{}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads a project's usage rows from the `/v1` usage endpoint.",
		Attributes: map[string]schema.Attribute{
			"project_id":  schema.StringAttribute{MarkdownDescription: "The project's immutable ID.", Required: true},
			"granularity": schema.StringAttribute{MarkdownDescription: "Bucket width: `hour`, `day`, or `month`.", Optional: true, Computed: true, Validators: []validator.String{stringvalidator.OneOf("hour", "day", "month")}},
			"from":        schema.StringAttribute{MarkdownDescription: "Inclusive RFC 3339 bound. The API resolves it when omitted.", Optional: true, Computed: true, Validators: []validator.String{rfc3339}},
			"to":          schema.StringAttribute{MarkdownDescription: "Exclusive RFC 3339 bound. The API resolves it when omitted.", Optional: true, Computed: true, Validators: []validator.String{rfc3339}},
			"meter":       schema.StringAttribute{MarkdownDescription: "Optional billed meter filter.", Optional: true, Validators: []validator.String{stringvalidator.OneOf("delivery", "recording_delivery", "recording", "storage", "transcode", "transcribe", "transcribe_recording", "transcribe_addon")}},
			"tier":        schema.StringAttribute{MarkdownDescription: "Optional customer-visible protocol tier filter.", Optional: true, Validators: []validator.String{stringvalidator.OneOf("moq", "webtransport", "websocket", "rtmp", "srt", "webrtc", "sync", "hls", "fetch", "byob", "record")}},
			"items": schema.ListNestedAttribute{MarkdownDescription: "Long-format usage rows.", Computed: true, NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"start":                schema.StringAttribute{MarkdownDescription: "Bucket start, RFC 3339.", Computed: true},
				"project":              schema.StringAttribute{MarkdownDescription: "Project ID, or null for a project no longer in the organization.", Computed: true},
				"meter":                schema.StringAttribute{MarkdownDescription: "Billed meter.", Computed: true},
				"tier":                 schema.StringAttribute{MarkdownDescription: "Protocol tier, or null when the meter has no tier.", Computed: true},
				"quantity":             schema.StringAttribute{MarkdownDescription: "Meter quantity as decimal text.", Computed: true},
				"cost_micros":          schema.Int64Attribute{MarkdownDescription: "List-price cost in micro-USD.", Computed: true},
				"eligible_quantity":    schema.StringAttribute{MarkdownDescription: "Eligible always-on quantity, or null.", Computed: true},
				"eligible_cost_micros": schema.Int64Attribute{MarkdownDescription: "Eligible list-price cost in micro-USD, or null.", Computed: true},
			}}},
		},
	}
}

func (d *usageDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var c usageDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &c)...)
	if resp.Diagnostics.HasError() || c.From.IsNull() || c.To.IsNull() || c.From.IsUnknown() || c.To.IsUnknown() {
		return
	}
	from, errFrom := time.Parse(time.RFC3339Nano, c.From.ValueString())
	to, errTo := time.Parse(time.RFC3339Nano, c.To.ValueString())
	if errFrom != nil || errTo != nil {
		return
	}
	if !from.Before(to) {
		resp.Diagnostics.AddAttributeError(path.Root("from"), "Invalid usage time range", "from must be before to.")
	}
}

func (d *usageDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m usageDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	query := url.Values{}
	for name, v := range map[string]types.String{"granularity": m.Granularity, "from": m.From, "to": m.To, "meter": m.Meter, "tier": m.Tier} {
		if !v.IsNull() && !v.IsUnknown() {
			query.Set(name, v.ValueString())
		}
	}
	query.Set("limit", "10000")
	var usage client.Usage
	if err := d.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(m.ProjectID.ValueString(), "usage"), Query: query, Out: &usage}); err != nil {
		resp.Diagnostics.AddError("Reading usage", err.Error())
		return
	}
	seen := map[string]struct{}{}
	for usage.NextCursor != nil {
		cursor := *usage.NextCursor
		if cursor == "" {
			resp.Diagnostics.AddError("Reading usage", "The API returned an empty usage cursor.")
			return
		}
		if _, ok := seen[cursor]; ok {
			resp.Diagnostics.AddError("Reading usage", "The API repeated a usage cursor.")
			return
		}
		seen[cursor] = struct{}{}
		nextQuery := url.Values{}
		for key, values := range query {
			nextQuery[key] = append([]string(nil), values...)
		}
		nextQuery.Set("cursor", cursor)
		var next client.Usage
		if err := d.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(m.ProjectID.ValueString(), "usage"), Query: nextQuery, Out: &next}); err != nil {
			resp.Diagnostics.AddError("Reading usage", err.Error())
			return
		}
		usage.Items = append(usage.Items, next.Items...)
		usage.NextCursor = next.NextCursor
	}
	m.Granularity = types.StringValue(usage.Granularity)
	m.From = types.StringValue(usage.From)
	m.To = types.StringValue(usage.To)
	m.Items = make([]usageItem, len(usage.Items))
	for i, u := range usage.Items {
		m.Items[i] = usageItem{Start: types.StringValue(u.Start), Project: optionalString(u.Project), Meter: types.StringValue(u.Meter), Tier: optionalString(u.Tier), Quantity: types.StringValue(u.Quantity), CostMicros: types.Int64Value(u.CostMicros), EligibleQuantity: optionalString(u.EligibleQuantity), EligibleCostMicros: optionalInt64(u.EligibleCostMicros)}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// kixel_recordings

type recordingsDataSource struct{ client *client.Client }
type recordingsDataModel struct {
	ProjectID  types.String    `tfsdk:"project_id"`
	RuleID     types.String    `tfsdk:"rule_id"`
	Recordings []recordingItem `tfsdk:"recordings"`
}
type recordingItem struct {
	ID               types.String `tfsdk:"id"`
	Path             types.String `tfsdk:"path"`
	Format           types.String `tfsdk:"format"`
	Status           types.String `tfsdk:"status"`
	RuleID           types.String `tfsdk:"rule_id"`
	BucketID         types.String `tfsdk:"bucket_id"`
	ObjectPrefix     types.String `tfsdk:"object_prefix"`
	DurationMs       types.Int64  `tfsdk:"duration_ms"`
	StorageBytes     types.Int64  `tfsdk:"storage_bytes"`
	TranscriptStatus types.String `tfsdk:"transcript_status"`
	StartedAt        types.String `tfsdk:"started_at"`
	EndedAt          types.String `tfsdk:"ended_at"`
	ExpiresAt        types.String `tfsdk:"expires_at"`
}

func newRecordingsDataSource() datasource.DataSource { return &recordingsDataSource{} }
func (d *recordingsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_recordings"
}
func (d *recordingsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}
func (d *recordingsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computed := func(description string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: description, Computed: true}
	}
	resp.Schema = schema.Schema{MarkdownDescription: "Lists a project's recordings, optionally filtered by recording rule.", Attributes: map[string]schema.Attribute{
		"project_id": schema.StringAttribute{MarkdownDescription: "The project's immutable ID.", Required: true},
		"rule_id":    schema.StringAttribute{MarkdownDescription: "Only recordings made by this rule.", Optional: true},
		"recordings": schema.ListNestedAttribute{MarkdownDescription: "The project's recordings, newest first.", Computed: true, NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"id": computed("Recording ID."), "path": computed("Broadcast path."), "format": computed("`archive` or `hls`."), "status": computed("`live` or `ended`."), "rule_id": computed("Rule ID, or null."), "bucket_id": computed("Bucket ID, or null."), "object_prefix": computed("BYOB object prefix, or null."), "duration_ms": schema.Int64Attribute{MarkdownDescription: "Duration in milliseconds, or null while unknown.", Computed: true}, "storage_bytes": schema.Int64Attribute{MarkdownDescription: "Bytes held in storage.", Computed: true}, "transcript_status": computed("`pending`, `ready`, or `failed`, or null."), "started_at": computed("Start time, RFC 3339."), "ended_at": computed("End time, RFC 3339, or null."), "expires_at": computed("Expiry time, RFC 3339, or null."),
		}}},
	}}
}
func (d *recordingsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m recordingsDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	query := url.Values{}
	if !m.RuleID.IsNull() && !m.RuleID.IsUnknown() {
		query.Set("rule", m.RuleID.ValueString())
	}
	recordings, err := client.List[client.Recording](ctx, d.client, projectPath(m.ProjectID.ValueString(), "recordings"), query)
	if err != nil {
		resp.Diagnostics.AddError("Reading recordings", err.Error())
		return
	}
	m.Recordings = make([]recordingItem, len(recordings))
	for i, r := range recordings {
		m.Recordings[i] = recordingItem{ID: types.StringValue(r.ID), Path: types.StringValue(r.Path), Format: types.StringValue(r.Format), Status: types.StringValue(r.Status), RuleID: optionalString(r.RuleID), BucketID: optionalString(r.BucketID), ObjectPrefix: optionalString(r.ObjectPrefix), DurationMs: optionalInt64(r.DurationMs), StorageBytes: types.Int64Value(r.StorageBytes), TranscriptStatus: optionalString(r.TranscriptStatus), StartedAt: types.StringValue(r.StartedAt), EndedAt: optionalString(r.EndedAt), ExpiresAt: optionalString(r.ExpiresAt)}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

type rfc3339Validator struct{}

func (rfc3339Validator) Description(context.Context) string { return "must be an RFC 3339 timestamp" }
func (rfc3339Validator) MarkdownDescription(context.Context) string {
	return "must be an RFC 3339 timestamp"
}
func (rfc3339Validator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := time.Parse(time.RFC3339Nano, req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid RFC 3339 timestamp", "Use an RFC 3339 timestamp such as 2026-01-01T00:00:00Z.")
	}
}

func optionalInt64(v *int64) types.Int64 {
	if v == nil {
		return types.Int64Null()
	}
	return types.Int64Value(*v)
}
