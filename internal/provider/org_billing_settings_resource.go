package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

type orgBillingSettingsResource struct{ client *client.Client }

type orgBillingSettingsModel struct {
	OrgID          types.String `tfsdk:"org_id"`
	BillingContact types.String `tfsdk:"billing_contact"`
}

var (
	_ resource.ResourceWithConfigure   = &orgBillingSettingsResource{}
	_ resource.ResourceWithImportState = &orgBillingSettingsResource{}
)

func newOrgBillingSettingsResource() resource.Resource { return &orgBillingSettingsResource{} }

func (r *orgBillingSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_org_billing_settings"
}

// The API's billingRecipient follows org ownership while no contact is set,
// so it is deliberately left out of the schema.
func (r *orgBillingSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Where an organization's invoices and receipts are sent. This is a per-organization singleton: creating it overwrites any existing billing contact, and destroying it resets the contact to the organization's first owner.\n\nRequires the `owner` role and the `write:orgs/<org_id>/billing` grant. Use an Organization token with that grant, or an Account token of an organization owner. Project tokens cannot manage billing. Payment methods stay in the [Kixel dashboard](https://kixel.ai/project).",
		Attributes: map[string]schema.Attribute{
			"org_id": schema.StringAttribute{
				MarkdownDescription: "The organization's immutable ID, such as the `org` attribute of a `kixel_project`. Changing this replaces the resource.",
				Required:            true,
				Validators:          []validator.String{orgIDValidator},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"billing_contact": schema.StringAttribute{
				MarkdownDescription: "Email address that receives invoices and receipts, in lowercase with an ASCII (punycode) domain. Omit it or set it to null to use the organization's first owner.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
					trimmedStringValidator{name: "billing contact"},
					canonicalEmailValidator{},
				},
			},
		},
	}
}

func (r *orgBillingSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *orgBillingSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan orgBillingSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	settings, err := r.patch(ctx, plan.OrgID, plan.BillingContact)
	if err != nil {
		orgBillingError(&resp.Diagnostics, "Setting organization billing settings", plan.OrgID, err)
		return
	}
	plan.BillingContact = optionalString(settings.BillingContact)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *orgBillingSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state orgBillingSettingsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var settings client.BillingSettings
	err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: orgBillingPath(state.OrgID), Out: &settings})
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		orgBillingError(&resp.Diagnostics, "Reading organization billing settings", state.OrgID, err)
		return
	}
	state.BillingContact = optionalString(settings.BillingContact)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Changing org_id replaces the resource, so every update changes the contact.
func (r *orgBillingSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan orgBillingSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	settings, err := r.patch(ctx, plan.OrgID, plan.BillingContact)
	if err != nil {
		orgBillingError(&resp.Diagnostics, "Updating organization billing settings", plan.OrgID, err)
		return
	}
	plan.BillingContact = optionalString(settings.BillingContact)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *orgBillingSettingsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state orgBillingSettingsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := r.patch(ctx, state.OrgID, types.StringNull()); err != nil && !client.IsNotFound(err) {
		orgBillingError(&resp.Diagnostics, "Resetting organization billing settings", state.OrgID, err)
	}
}

func (r *orgBillingSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" || strings.Contains(req.ID, "/") {
		resp.Diagnostics.AddError("Invalid import ID", "An organization billing settings import ID must be a non-empty organization ID without '/'.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("org_id"), req.ID)...)
}

// patch sets the contact. A null contact is sent as an explicit JSON null,
// which routes invoices to the org's first owner.
func (r *orgBillingSettingsResource) patch(ctx context.Context, org, contact types.String) (*client.BillingSettings, error) {
	var settings client.BillingSettings
	err := r.client.Do(ctx, client.Request{
		Method: http.MethodPatch, Path: orgBillingPath(org),
		Body: client.BillingSettingsPatch{BillingContact: client.SetPtr(contact.ValueStringPointer())},
		Safe: true, Out: &settings,
	})
	if err != nil {
		return nil, err
	}
	return &settings, nil
}

func orgBillingPath(org types.String) string {
	return "/orgs/" + client.Escape(org.ValueString()) + "/billing/settings"
}

func orgBillingError(diags *diag.Diagnostics, summary string, org types.String, err error) {
	if client.HasCode(err, "forbidden") {
		diags.AddError("Organization billing access forbidden", fmt.Sprintf("%s requires the Owner role and the write:orgs/%s/billing grant. Use an Organization token with that grant, or an Account token of an organization owner. A Project token cannot manage billing. API error: %s", summary, org.ValueString(), err))
		return
	}
	diags.AddError(summary, err.Error())
}
