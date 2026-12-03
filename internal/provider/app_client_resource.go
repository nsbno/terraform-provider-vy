package provider

import (
	"context"
	"fmt"
	"regexp"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/nsbno/terraform-provider-vy/internal/central_cognito"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// idFollowsNameModifier keeps the planned `id` in sync with `name`, since Update() always sets id to name
var _ planmodifier.String = idFollowsNameModifier{}

type idFollowsNameModifier struct{}

func (m idFollowsNameModifier) Description(ctx context.Context) string {
	return "the id mirrors the name attribute"
}

func (m idFollowsNameModifier) MarkdownDescription(ctx context.Context) string {
	return "the `id` mirrors the `name` attribute"
}

func (m idFollowsNameModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	var name types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("name"), &name)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.PlanValue = name
}

// clientSecretArnModifier keeps the ARN once the secret is in Secrets Manager,
// and plans it as unknown when turning on rotation puts the secret there
var _ planmodifier.String = clientSecretArnModifier{}

type clientSecretArnModifier struct{}

func (m clientSecretArnModifier) Description(ctx context.Context) string {
	return "the ARN is set once rotation is turned on, and kept after that"
}

func (m clientSecretArnModifier) MarkdownDescription(ctx context.Context) string {
	return "the ARN is set once `auto_rotation` is turned on, and kept after that"
}

func (m clientSecretArnModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !req.StateValue.IsNull() {
		resp.PlanValue = req.StateValue
		return
	}

	var rotation types.Object
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("auto_rotation"), &rotation)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if rotation.IsNull() {
		resp.PlanValue = types.StringNull()
		return
	}
	if rotation.IsUnknown() {
		resp.PlanValue = types.StringUnknown()
		return
	}

	enabled, _ := rotation.Attributes()["enabled"].(types.Bool)
	if enabled.IsUnknown() || enabled.ValueBool() {
		resp.PlanValue = types.StringUnknown()
	} else {
		resp.PlanValue = types.StringNull()
	}
}

var _ resource.ResourceWithModifyPlan = &AppClientResource{}

// ModifyPlan warns when `auto_rotation` is left out of the config of a client that has rotation turned on.
// Leaving it out keeps the rotation, so the plan has no change, and someone who removes the block to stop
// the rotation wouldn't see that it goes on.
func (r *AppClientResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// Nothing to warn about when the client is created or destroyed
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	var configured, current types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("auto_rotation"), &configured)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("auto_rotation"), &current)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !configured.IsNull() || !isTurnedOn(current) {
		return
	}

	// A replaced client is created from the configuration, so it gets no rotation. The attribute modifiers
	// have not added their paths to resp.RequiresReplace yet, so look at what changes instead.
	if replacesClient(ctx, req, resp) {
		// A new client without a secret has no rotation to keep, and ValidateConfig rejects `auto_rotation` on it
		var clientType types.String
		var generateSecret types.Bool
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("type"), &clientType)...)
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("generate_secret"), &generateSecret)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if !clientType.IsUnknown() && !generateSecret.IsUnknown() && clientHasNoSecret(clientType, generateSecret) {
			return
		}

		resp.Diagnostics.AddAttributeWarning(
			path.Root("auto_rotation"),
			"The new client will not rotate its secret",
			"This change replaces the client, and `auto_rotation` is not in the configuration, so the new client "+
				"gets no rotation. Add `auto_rotation` to keep the rotation on the new client.",
		)

		return
	}

	resp.Diagnostics.AddAttributeWarning(
		path.Root("auto_rotation"),
		"Client secret rotation is still on",
		"`auto_rotation` is not in the configuration, but the client secret is still rotated. "+
			"Removing the block does not stop the rotation. Set `auto_rotation = { enabled = false }` to stop it, "+
			"or add the block back to keep it on. If the client is replaced for another reason, such as "+
			"`terraform apply -replace`, the new client gets no rotation unless `auto_rotation` is in the configuration.",
	)
}

// replacesClient tells whether the plan changes `type` or `generate_secret`, which both replace the client
func replacesClient(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) bool {
	var plannedType, currentType types.String
	var plannedGenerate, currentGenerate types.Bool
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("type"), &plannedType)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("type"), &currentType)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("generate_secret"), &plannedGenerate)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("generate_secret"), &currentGenerate)...)
	if resp.Diagnostics.HasError() {
		return false
	}

	return !plannedType.Equal(currentType) || !plannedGenerate.Equal(currentGenerate)
}

// clientHasNoSecret tells whether a client with this configuration gets no secret: `generate_secret` decides
// when it is set, otherwise only `frontend` clients have none
func clientHasNoSecret(clientType types.String, generateSecret types.Bool) bool {
	if !generateSecret.IsNull() {
		return !generateSecret.ValueBool()
	}

	return clientType.ValueString() == "frontend"
}

var _ resource.ResourceWithValidateConfig = &AppClientResource{}

// ValidateConfig rejects turning on `auto_rotation` for a client that has no secret
func (r *AppClientResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var rotation types.Object
	var clientType types.String
	var generateSecret types.Bool

	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("auto_rotation"), &rotation)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("type"), &clientType)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("generate_secret"), &generateSecret)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if rotation.IsNull() || rotation.IsUnknown() || clientType.IsUnknown() || generateSecret.IsUnknown() {
		return
	}

	// An omitted `enabled` is null in the config and defaults to true
	enabled, _ := rotation.Attributes()["enabled"].(types.Bool)
	if enabled.IsUnknown() || (!enabled.IsNull() && !enabled.ValueBool()) {
		return
	}

	if clientHasNoSecret(clientType, generateSecret) {
		resp.Diagnostics.AddAttributeError(
			path.Root("auto_rotation"),
			"Client has no secret to rotate",
			"`auto_rotation` is only for clients with a secret. Use the `backend` type or set `generate_secret = true`, "+
				"or set `auto_rotation = { enabled = false }`.",
		)
	}
}

// The API's schedule for a number of days, like rate(30 days)
var scheduleInDaysPattern = regexp.MustCompile(`^rate\((\d+) days?\)$`)

var autoRotationAttributeTypes = map[string]attr.Type{
	"enabled":       types.BoolType,
	"schedule_days": types.Int64Type,
}

type AutoRotationModel struct {
	Enabled      types.Bool  `tfsdk:"enabled"`
	ScheduleDays types.Int64 `tfsdk:"schedule_days"`
}

var _ validator.String = frontendOrBackendValidator{}

type frontendOrBackendValidator struct{}

func (t frontendOrBackendValidator) Description(ctx context.Context) string {
	return "type must be either 'frontend' or 'backend'"
}

func (t frontendOrBackendValidator) MarkdownDescription(ctx context.Context) string {
	return "type must be either `frontend` or `backend`"
}

func (t frontendOrBackendValidator) ValidateString(ctx context.Context, request validator.StringRequest, response *validator.StringResponse) {
	var str = request.ConfigValue

	if str.IsUnknown() || str.IsNull() {
		return
	}

	if str.ValueString() != "frontend" && str.ValueString() != "backend" {
		response.Diagnostics.AddAttributeError(
			request.Path,
			"Invalid app client type",
			fmt.Sprintf("The app client must either be 'frontend' or 'backend'. Got: '%s'.", str.ValueString()),
		)

		return
	}
}

func NewAppClientResource() resource.Resource {
	return &AppClientResource{}
}

type AppClientResource struct {
	client *central_cognito.Client
}

type AppClientResourceModel struct {
	Id             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Scopes         []string     `tfsdk:"scopes"`
	Type           types.String `tfsdk:"type"`
	CallbackUrls   []string     `tfsdk:"callback_urls"`
	LogoutUrls     []string     `tfsdk:"logout_urls"`
	GenerateSecret types.Bool   `tfsdk:"generate_secret"`
	ClientId       types.String `tfsdk:"client_id"`
	ClientSecret   types.String `tfsdk:"client_secret"`
	// AutoRotationModel, as an object since the plan can have it unknown
	AutoRotation    types.Object `tfsdk:"auto_rotation"`
	ClientSecretArn types.String `tfsdk:"client_secret_arn"`
}

func (r *AppClientResource) Metadata(ctx context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_app_client"
}

func (r *AppClientResource) Schema(ctx context.Context, request resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "App clients are the user pool authentication resources attached to your app. " +
			"Use an app client to configure the permitted authentication actions towards a resource server.",

		Attributes: map[string]schema.Attribute{
			// id is required by the SDKv2 testing framework.
			// See https://www.terraform.io/plugin/framework/acctests#implement-id-attribute
			// TODO: Later, this is probably going to be the generated ID from cognito.
			"id": schema.StringAttribute{
				Computed: true,
				PlanModifiers: []planmodifier.String{
					idFollowsNameModifier{},
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of this app client",
				Required:            true,
			},
			"scopes": schema.SetAttribute{
				MarkdownDescription: "Scopes that this client has access to",
				Optional:            true,
				ElementType:         types.StringType,
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "The use-case for this app client. Used to automatically add OAuth options. " +
					"Must be either `frontend` or `backend`.",
				Required: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					frontendOrBackendValidator{},
				},
			},
			"callback_urls": schema.ListAttribute{
				MarkdownDescription: "Callback URLs to use. Used together with `type` set to `frontend`.",
				Optional:            true,
				ElementType:         types.StringType,
			},
			"logout_urls": schema.ListAttribute{
				MarkdownDescription: "Logout URLs to use. Used together with `type` set to `frontend`.",
				Optional:            true,
				ElementType:         types.StringType,
			},
			"generate_secret": schema.BoolAttribute{
				MarkdownDescription: "Should a secret be generated? Automatically set by `type`, but you're able to override it with this option.",
				Optional:            true,
				Computed:            true, // The backend can change it if it is not set by the user.
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.RequiresReplace(),
					boolplanmodifier.UseStateForUnknown(),
				},
			},
			"client_id": schema.StringAttribute{
				MarkdownDescription: "The ID used for your client to authenticate itself. ",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"client_secret": schema.StringAttribute{
				MarkdownDescription: "A secret used for your client to authenticate itself. " +
					"Only populated when using the `backend` type.",
				Computed:  true,
				Sensitive: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"auto_rotation": schema.SingleNestedAttribute{
				MarkdownDescription: "Rotates the client secret automatically. Only for clients with a secret. " +
					"The secret is then stored in Secrets Manager, where your account can read it with `client_secret_arn`. " +
					"Leaving this out keeps the current rotation, so set `enabled = false` to stop it. " +
					"Stopping keeps the secret in Secrets Manager.",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.Object{
					objectplanmodifier.UseStateForUnknown(),
				},
				Attributes: map[string]schema.Attribute{
					"enabled": schema.BoolAttribute{
						MarkdownDescription: "Whether the secret rotates. Defaults to `true`.",
						Optional:            true,
						Computed:            true,
						Default:             booldefault.StaticBool(true),
					},
					"schedule_days": schema.Int64Attribute{
						MarkdownDescription: "How many days there are between rotations, from 1 to 1000. Defaults to `30`.",
						Optional:            true,
						Computed:            true,
						Default:             int64default.StaticInt64(30),
						Validators: []validator.Int64{
							int64validator.Between(1, 1000),
						},
					},
				},
			},
			"client_secret_arn": schema.StringAttribute{
				MarkdownDescription: "The ARN of the secret in Secrets Manager that holds the client secret, once `auto_rotation` is turned on. " +
					"Read the secret from there, since `client_secret` is outdated after a rotation until the next refresh.",
				Computed: true,
				PlanModifiers: []planmodifier.String{
					clientSecretArnModifier{},
				},
			},
		},
	}
}

func (c *AppClientResource) Configure(ctx context.Context, request resource.ConfigureRequest, response *resource.ConfigureResponse) {
	// Prevent panic if the provider has not been configured.
	if request.ProviderData == nil {
		return
	}

	configuration, ok := request.ProviderData.(*VyProviderConfiguration)

	if !ok {
		response.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *VyProviderConfiguration, got: %T. Please report this issue to the provider developers.", request.ProviderData),
		)

		return
	}

	c.client = configuration.CognitoClient
}

func (ac AppClientResourceModel) toDomain(domain *central_cognito.AppClient) {
	domain.Name = ac.Name.ValueString()
	domain.Type = ac.Type.ValueString()

	// The remote expects it to always be a list.
	if ac.Scopes == nil {
		domain.Scopes = []string{}
	} else {
		domain.Scopes = ac.Scopes
	}

	if ac.CallbackUrls == nil {
		domain.CallbackUrls = []string{}
	} else {
		domain.CallbackUrls = ac.CallbackUrls
	}

	if ac.LogoutUrls == nil {
		domain.LogoutUrls = []string{}
	} else {
		domain.LogoutUrls = ac.LogoutUrls
	}

	if !ac.GenerateSecret.IsNull() {
		value := ac.GenerateSecret.ValueBool()
		domain.GenerateSecret = &value
	}
}

// autoRotationToDomain returns the rotation to send, or nil to send none
func autoRotationToDomain(ctx context.Context, rotation types.Object) (*central_cognito.AutoRotation, diag.Diagnostics) {
	if rotation.IsNull() || rotation.IsUnknown() {
		return nil, nil
	}

	var model AutoRotationModel
	diags := rotation.As(ctx, &model, basetypes.ObjectAsOptions{})

	return &central_cognito.AutoRotation{
		Enabled:  model.Enabled.ValueBool(),
		Schedule: scheduleFromDays(model.ScheduleDays.ValueInt64()),
	}, diags
}

func scheduleFromDays(days int64) string {
	if days == 1 {
		return "rate(1 day)"
	}

	return fmt.Sprintf("rate(%d days)", days)
}

// autoRotationFromDomain returns the rotation from the remote. The remote has no rotation for a client
// whose secret was never put in Secrets Manager, so a prior rotation that is turned off is kept.
// A schedule that isn't a number of days, such as one set outside Terraform, is a warning. The state then
// has no schedule_days, so that refresh still works and the next plan shows the change that sets it.
func autoRotationFromDomain(remote *central_cognito.AutoRotation, prior types.Object) (types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics

	if remote == nil {
		if isTurnedOff(prior) {
			return prior, diags
		}

		return types.ObjectNull(autoRotationAttributeTypes), diags
	}

	match := scheduleInDaysPattern.FindStringSubmatch(remote.Schedule)
	if match == nil {
		diags.AddAttributeWarning(
			path.Root("auto_rotation").AtName("schedule_days"),
			"Unsupported rotation schedule",
			fmt.Sprintf("The client secret rotates on the schedule %q, which isn't a number of days, "+
				"so Terraform can't show it in days. Set `auto_rotation` with `schedule_days` and apply to replace it.", remote.Schedule),
		)

		// Without a prior, as on import, there is nothing to compare with
		if prior.IsNull() || prior.IsUnknown() {
			return types.ObjectNull(autoRotationAttributeTypes), diags
		}

		// The schedule is left out of the state, so it differs from any config and the next plan sets it
		return types.ObjectValueMust(autoRotationAttributeTypes, map[string]attr.Value{
			"enabled":       types.BoolValue(remote.Enabled),
			"schedule_days": types.Int64Null(),
		}), diags
	}

	days, _ := strconv.ParseInt(match[1], 10, 64)

	return types.ObjectValueMust(autoRotationAttributeTypes, map[string]attr.Value{
		"enabled":       types.BoolValue(remote.Enabled),
		"schedule_days": types.Int64Value(days),
	}), diags
}

func isTurnedOn(rotation types.Object) bool {
	if rotation.IsNull() || rotation.IsUnknown() {
		return false
	}

	enabled, ok := rotation.Attributes()["enabled"].(types.Bool)

	return ok && !enabled.IsUnknown() && enabled.ValueBool()
}

func isTurnedOff(rotation types.Object) bool {
	if rotation.IsNull() || rotation.IsUnknown() {
		return false
	}

	enabled, ok := rotation.Attributes()["enabled"].(types.Bool)

	return ok && !enabled.IsUnknown() && !enabled.ValueBool()
}

// urlsFromDomain returns the URLs from the remote. The remote returns an empty list both when the
// attribute is unset and when it is an empty list, so an empty result keeps the form of the prior value:
// null if it was unset, an empty list if it was an empty list.
func urlsFromDomain(remote []string, prior []string) []string {
	if len(remote) > 0 {
		return remote
	}

	if prior == nil {
		return nil
	}

	return []string{}
}

// appClientResourceDataFromDomain sets state from the remote app client.
// prior is the plan or prior state, used to keep empty URL lists as null or empty lists.
// Pass an empty model when there is no prior value, such as on import.
func appClientResourceDataFromDomain(domain central_cognito.AppClient, prior AppClientResourceModel, state *AppClientResourceModel) diag.Diagnostics {
	state.Id = types.StringValue(domain.Name)
	state.Name = types.StringValue(domain.Name)
	state.Scopes = domain.Scopes
	state.Type = types.StringValue(domain.Type)

	state.CallbackUrls = urlsFromDomain(domain.CallbackUrls, prior.CallbackUrls)
	state.LogoutUrls = urlsFromDomain(domain.LogoutUrls, prior.LogoutUrls)

	if domain.GenerateSecret != nil {
		state.GenerateSecret = types.BoolValue(*domain.GenerateSecret)
	}

	if domain.ClientId != nil {
		state.ClientId = types.StringValue(*domain.ClientId)
	}

	if domain.ClientSecret != nil {
		state.ClientSecret = types.StringValue(*domain.ClientSecret)
	}

	autoRotation, diags := autoRotationFromDomain(domain.AutoRotation, prior.AutoRotation)
	state.AutoRotation = autoRotation

	if domain.ClientSecretArn != nil {
		state.ClientSecretArn = types.StringValue(*domain.ClientSecretArn)
	} else {
		state.ClientSecretArn = types.StringNull()
	}

	return diags
}

func (r AppClientResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data AppClientResourceModel

	diags := req.Config.Get(ctx, &data)
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}

	data.Id = data.Name

	var appClient central_cognito.AppClient
	data.toDomain(&appClient)

	// The config leaves out the defaults, so the rotation is read from the plan
	var plannedRotation types.Object
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("auto_rotation"), &plannedRotation)...)
	data.AutoRotation = plannedRotation

	appClient.AutoRotation, diags = autoRotationToDomain(ctx, plannedRotation)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	var createdAppClient, err = r.client.CreateAppClient(appClient)
	if err != nil {
		diags = diag.Diagnostics{}
		diags.AddError(
			"Could not create app client",
			fmt.Sprintf("App client with name %s could not be created: %s", appClient.Name, err.Error()),
		)
		resp.Diagnostics.Append(diags...)

		return
	}

	var createdAppClientResource AppClientResourceModel
	resp.Diagnostics.Append(appClientResourceDataFromDomain(*createdAppClient, data, &createdAppClientResource)...)

	// The API did not return the rotation, so the state keeps the planned one. The next plan then
	// updates the client in place, and the client is not tainted.
	if appClient.AutoRotation != nil && appClient.AutoRotation.Enabled && createdAppClient.AutoRotation == nil {
		createdAppClientResource.AutoRotation = plannedRotation
		resp.Diagnostics.AddAttributeWarning(
			path.Root("auto_rotation"),
			"Client secret rotation was not turned on",
			"The app client was created, but the API did not return a rotation for it. "+
				"The API may not support `auto_rotation` yet. The next plan tries to turn it on.",
		)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &createdAppClientResource)...)
}

func (r AppClientResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data AppClientResourceModel

	diags := req.State.Get(ctx, &data)
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}

	var server central_cognito.AppClient
	err := r.client.ReadAppClient(data.Name.ValueString(), &server)
	if err != nil {
		diags = diag.Diagnostics{}
		diags.AddError(
			"Unable to read app client",
			fmt.Sprintf("Can't read app client %s: %s", data.Name.ValueString(), err.Error()),
		)
		resp.Diagnostics.Append(diags...)
		return
	}

	var newState AppClientResourceModel
	resp.Diagnostics.Append(appClientResourceDataFromDomain(server, data, &newState)...)
	if resp.Diagnostics.HasError() {
		return
	}

	diags = resp.State.Set(ctx, &newState)
	resp.Diagnostics.Append(diags...)
}

func (r AppClientResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data AppClientResourceModel
	var state AppClientResourceModel

	diags := req.Plan.Get(ctx, &data)
	resp.Diagnostics.Append(diags...)

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	// I don't know why, but after the upgrade to the new terraform provider framework,
	// null values are still marked as unkown in the plan.
	if data.ClientSecret.IsUnknown() && state.ClientSecret.IsNull() {
		data.ClientSecret = state.ClientSecret
	}

	if resp.Diagnostics.HasError() {
		return
	}

	data.Id = data.Name

	var appClient central_cognito.AppClient
	data.toDomain(&appClient)

	// Only sent when it is in the config, since the API keeps the current rotation when it is left out
	var configuredRotation types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("auto_rotation"), &configuredRotation)...)

	var rotation *central_cognito.AutoRotation
	if !configuredRotation.IsNull() {
		rotation, diags = autoRotationToDomain(ctx, data.AutoRotation)
		resp.Diagnostics.Append(diags...)
	}
	if resp.Diagnostics.HasError() {
		return
	}

	updatedAppClient, err := r.client.UpdateAppClient(state.Name.ValueString(), central_cognito.AppClientUpdateRequest{
		Name:         appClient.Name,
		Scopes:       appClient.Scopes,
		CallbackUrls: appClient.CallbackUrls,
		LogoutUrls:   appClient.LogoutUrls,
		AutoRotation: rotation,
	})
	if err != nil {
		diags = diag.Diagnostics{}
		diags.AddError(
			"Unable to update app client",
			fmt.Sprintf("Can't update app client %s: %s", state.Name.ValueString(), err.Error()),
		)
		resp.Diagnostics.Append(diags...)
		return
	}

	// The plan has these unknown when the update can change them
	var remote AppClientResourceModel
	resp.Diagnostics.Append(appClientResourceDataFromDomain(*updatedAppClient, data, &remote)...)
	if data.AutoRotation.IsUnknown() {
		data.AutoRotation = remote.AutoRotation
	}
	if data.ClientSecretArn.IsUnknown() {
		data.ClientSecretArn = remote.ClientSecretArn
	}

	diags = resp.State.Set(ctx, &data)
	resp.Diagnostics.Append(diags...)
}

func (r AppClientResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data AppClientResourceModel

	diags := req.State.Get(ctx, &data)
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteAppClient(data.Name.ValueString())
	if err != nil {
		diags = diag.Diagnostics{}
		diags.AddError(
			"Unable to delete app client",
			fmt.Sprintf("Can't delete app client %s: %s", data.Name.ValueString(), err.Error()),
		)
		resp.Diagnostics.Append(diags...)
		return
	}

	resp.State.RemoveResource(ctx)
}

// ImportState imports an existing app client into the state.
// If it doesn't find a app client in the system, it will try to import from old delegated cognito.
//
// Because the new system uses names as its primary key, it is dual function.
// To import an existing app client, use the name of the app client.
// To import from the old system, the `client_id` must be used.
func (r AppClientResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var importedAppClient central_cognito.AppClient

	err := r.client.ReadAppClient(req.ID, &importedAppClient)

	if err != nil {
		err = r.client.ImportAppClient(req.ID, &importedAppClient)

		if err != nil {
			resp.Diagnostics.AddError(
				"Unable to import app client",
				fmt.Sprintf("The app client could not be found in the new or old delegated Cognito.\nUnderlying error: %s", err),
			)
			return
		}
	}

	var appClientData AppClientResourceModel
	resp.Diagnostics.Append(appClientResourceDataFromDomain(importedAppClient, AppClientResourceModel{}, &appClientData)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &appClientData)...)
}
