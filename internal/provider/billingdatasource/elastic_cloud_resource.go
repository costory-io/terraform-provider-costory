package billingdatasource

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
)

var (
	_ resource.Resource                = &elasticCloudResource{}
	_ resource.ResourceWithConfigure   = &elasticCloudResource{}
	_ resource.ResourceWithModifyPlan  = &elasticCloudResource{}
	_ resource.ResourceWithImportState = &elasticCloudResource{}
)

type elasticCloudResource struct {
	renameGuard

	client *costoryapi.Client
}

type elasticCloudResourceModel struct {
	ID             types.String `tfsdk:"id"`
	Status         types.String `tfsdk:"status"`
	Name           types.String `tfsdk:"name"`
	Type           types.String `tfsdk:"type"`
	APIKey         types.String `tfsdk:"api_key"`
	OrganizationID types.String `tfsdk:"organization_id"`
	BQTableURI     types.String `tfsdk:"bq_table_uri"`
	StartDate      types.String `tfsdk:"start_date"`
}

// NewElasticCloudResource returns the Elastic Cloud billing datasource resource.
func NewElasticCloudResource() resource.Resource {
	return &elasticCloudResource{}
}

func (r *elasticCloudResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = fmt.Sprintf("%s_billing_datasource_elastic_cloud", req.ProviderTypeName)
}

func (r *elasticCloudResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Creates a Costory Elastic Cloud billing datasource. See the full documentation [here](https://docs.[REDACTED]/setup/billing#elastic-cloud).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Billing datasource ID returned by Costory.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"status": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Datasource status returned by Costory.",
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: nameDescription,
			},
			"type": schema.StringAttribute{
				Computed:            true,
				Default:             stringdefault.StaticString("ElasticCloud"),
				MarkdownDescription: "Datasource type. Always `ElasticCloud` for this resource.",
			},
			"api_key": schema.StringAttribute{
				Required:            true,
				Sensitive:           true,
				MarkdownDescription: "Elastic Cloud API key used to fetch billing data. Changing it updates the datasource in place and keeps its data.",
			},
			"organization_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Elastic Cloud organization ID.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"bq_table_uri": schema.StringAttribute{
				Computed:            true,
				Sensitive:           true,
				MarkdownDescription: "BigQuery table URI created by Costory for billing data.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"start_date": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional filter start date (ISO-8601).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
		},
	}
}

func (r *elasticCloudResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*costoryapi.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected resource configure type",
			fmt.Sprintf("Expected *costoryapi.Client, got: %T. This is always a provider implementation bug.", req.ProviderData),
		)
		return
	}

	r.client = client
}

func (r *elasticCloudResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError(
			"Unconfigured Costory client",
			"The provider did not configure the Costory API client for the resource.",
		)
		return
	}

	var plan elasticCloudResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	createRequest := plan.toRequestModel()

	if err := r.client.ValidateElasticCloudBillingDatasource(ctx, createRequest); err != nil {
		resp.Diagnostics.AddError(
			"Unable to validate Elastic Cloud billing datasource",
			err.Error(),
		)
		return
	}

	created, err := r.client.CreateElasticCloudBillingDatasource(ctx, createRequest)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to create Elastic Cloud billing datasource",
			err.Error(),
		)
		return
	}

	plan.ID = types.StringValue(created.ID)
	plan.mergeAPIResponse(created)

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *elasticCloudResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError(
			"Unconfigured Costory client",
			"The provider did not configure the Costory API client for the resource.",
		)
		return
	}

	var state elasticCloudResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	current, err := r.client.GetElasticCloudBillingDatasource(ctx, state.ID.ValueString())
	if err != nil {
		if errors.Is(err, costoryapi.ErrNotFound) {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Unable to read Elastic Cloud billing datasource",
			err.Error(),
		)
		return
	}

	state.mergeAPIResponse(current)
	if state.ID.IsNull() || state.ID.IsUnknown() {
		state.ID = types.StringValue(current.ID)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *elasticCloudResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	updateDatasource(ctx, r.client, req, resp, "ElasticCloud", map[string]string{
		"api_key": "apiKey",
	})
}

func (r *elasticCloudResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError(
			"Unconfigured Costory client",
			"The provider did not configure the Costory API client for the resource.",
		)
		return
	}

	var state elasticCloudResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteBillingDatasource(ctx, state.ID.ValueString())
	if err != nil && !errors.Is(err, costoryapi.ErrNotFound) {
		resp.Diagnostics.AddError(
			"Unable to delete Elastic Cloud billing datasource",
			err.Error(),
		)
		return
	}
}

func (r *elasticCloudResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (m elasticCloudResourceModel) toRequestModel() costoryapi.ElasticCloudBillingDatasourceRequest {
	req := costoryapi.ElasticCloudBillingDatasourceRequest{
		Name:           m.Name.ValueString(),
		APIKey:         m.APIKey.ValueString(),
		OrganizationID: m.OrganizationID.ValueString(),
	}

	if !m.StartDate.IsNull() && !m.StartDate.IsUnknown() {
		value := m.StartDate.ValueString()
		req.StartDate = &value
	}

	return req
}

func (m *elasticCloudResourceModel) mergeAPIResponse(apiResponse *costoryapi.ElasticCloudBillingDatasource) {
	if apiResponse == nil {
		return
	}

	if apiResponse.ID != "" {
		m.ID = types.StringValue(apiResponse.ID)
	}

	m.Status = types.StringNull()
	if apiResponse.Status != nil {
		m.Status = types.StringValue(*apiResponse.Status)
	}

	if apiResponse.Name != "" {
		m.Name = types.StringValue(apiResponse.Name)
	}

	if apiResponse.Type != "" {
		m.Type = types.StringValue(apiResponse.Type)
	}

	if apiResponse.BQTableURI != "" {
		m.BQTableURI = types.StringValue(apiResponse.BQTableURI)
	}

	if apiResponse.OrganizationID != "" {
		m.OrganizationID = types.StringValue(apiResponse.OrganizationID)
	}

	if apiResponse.StartDate != nil {
		m.StartDate = types.StringValue(*apiResponse.StartDate)
	}
}
