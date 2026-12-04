package provider

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/nsbno/terraform-provider-vy/internal/central_cognito"
)

const testAccAppClient_ResourceServer = `
resource "vy_resource_server" "test" {
	identifier = "for-app-client-basic.acceptancetest.io"
	name = "some service"

	scopes = [
		{
			name = "read"
			description = "Allows for reading of stuff"	
		},
		{
			name = "modify"
			description = "Modify stuff"	
		}
	]
}
`

const testAccAppClient_Frontend = testAcc_ProviderConfig + testAccAppClient_ResourceServer + `
resource "vy_app_client" "frontend" {
	name = "app_client_frontend.acceptancetest.io"
	type = "frontend"
	scopes = [
		"${vy_resource_server.test.identifier}/read"
	]
	callback_urls = ["https://example.com/callback"]
	logout_urls = ["https://example.com/logout"]
}
`

const testAccAppClient_FrontendAddedScope = testAcc_ProviderConfig + testAccAppClient_ResourceServer + `
resource "vy_app_client" "frontend" {
	name = "app_client_frontend.acceptancetest.io"
	type = "frontend"
	scopes = [
		"${vy_resource_server.test.identifier}/read",
		"${vy_resource_server.test.identifier}/modify",
	]
	callback_urls = ["https://example.com/callback"]
	logout_urls = ["https://example.com/logout"]
}
`

func TestAccAppClient_Frontend(t *testing.T) {
	expected_resource_name := "vy_app_client.frontend"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFakeCognitoProviderFactories(t),
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{
				Config: testAccAppClient_Frontend,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(expected_resource_name, "client_id"),
					resource.TestCheckNoResourceAttr(expected_resource_name, "client_secret"),
					resource.TestCheckResourceAttr(expected_resource_name, "generate_secret", "false"),
				),
			},
			{
				Config: testAccAppClient_FrontendAddedScope,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(expected_resource_name, "client_id"),
					resource.TestCheckNoResourceAttr(expected_resource_name, "client_secret"),
					resource.TestCheckResourceAttr(expected_resource_name, "generate_secret", "false"),
				),
			},
		},
	})
}

const testAccAppClient_Backend = testAcc_ProviderConfig + testAccAppClient_ResourceServer + `
resource "vy_app_client" "backend" {
	name = "app_client_backend.acceptancetest.io"
	type = "backend"
	scopes = [
		"${vy_resource_server.test.identifier}/read",
		"${vy_resource_server.test.identifier}/modify",
	]
}
`

const testAccAppClient_BackendRemoveScope = testAcc_ProviderConfig + testAccAppClient_ResourceServer + `
resource "vy_app_client" "backend" {
	name = "app_client_backend.acceptancetest.io"
	type = "backend"
	scopes = [
		"${vy_resource_server.test.identifier}/read",
	]
}
`

func TestAccAppClient_Backend(t *testing.T) {
	expected_resource_name := "vy_app_client.backend"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFakeCognitoProviderFactories(t),
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{
				Config: testAccAppClient_Backend,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(expected_resource_name, "client_id"),
					resource.TestCheckResourceAttrSet(expected_resource_name, "client_secret"),
					resource.TestCheckResourceAttr(expected_resource_name, "generate_secret", "true"),
				),
			},
			{
				Config: testAccAppClient_BackendRemoveScope,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(expected_resource_name, "client_id"),
					resource.TestCheckResourceAttrSet(expected_resource_name, "client_secret"),
					resource.TestCheckResourceAttr(expected_resource_name, "generate_secret", "true"),
				),
			},
		},
	})
}

const testAccAppClient_Complex = testAcc_ProviderConfig + testAccAppClient_ResourceServer + `
resource "vy_app_client" "complex" {
  name = "app_client_complex.acceptancetest.io"

  type = "frontend"
  generate_secret = true

  callback_urls   = [
    "http://localhost:3000/auth/callback",
    "https://example.com/auth/callback"
  ]
  logout_urls = [
    "http://localhost:3000/logout",
    "https://example.com/logout"
  ]

  scopes = [
    "email",
    "openid",
    "phone",
    "profile"
  ]
}
`

func TestAccAppClient_Complex(t *testing.T) {
	expected_resource_name := "vy_app_client.complex"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFakeCognitoProviderFactories(t),
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{
				Config: testAccAppClient_Complex,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(expected_resource_name, "client_id"),
					resource.TestCheckResourceAttrSet(expected_resource_name, "client_secret"),
					resource.TestCheckResourceAttr(expected_resource_name, "generate_secret", "true"),
				),
			},
		},
	})
}

func TestAppClientToDomain_SendsEmptyScopesWhenScopesAreNull(t *testing.T) {
	model := AppClientResourceModel{
		Name: types.StringValue("my-app"),
		Type: types.StringValue("backend"),
	}

	var domain central_cognito.AppClient
	model.toDomain(&domain)

	if domain.Scopes == nil {
		t.Fatalf("expected Scopes to be an empty list, got nil")
	}

	body, err := json.Marshal(domain)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(body), `"scopes":[]`) {
		t.Errorf("expected scopes to be sent as an empty list, got: %s", body)
	}
}

// appClientStateList stores the model in a Terraform state and returns the list attribute at name.
func appClientStateList(t *testing.T, model AppClientResourceModel, name string) types.List {
	t.Helper()
	ctx := context.Background()

	var schemaResponse fwresource.SchemaResponse
	(&AppClientResource{}).Schema(ctx, fwresource.SchemaRequest{}, &schemaResponse)

	state := tfsdk.State{
		Schema: schemaResponse.Schema,
		Raw:    tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(ctx), nil),
	}
	if diags := state.Set(ctx, &model); diags.HasError() {
		t.Fatalf("unexpected error setting state: %v", diags)
	}

	var list types.List
	if diags := state.GetAttribute(ctx, path.Root(name), &list); diags.HasError() {
		t.Fatalf("unexpected error reading %s from state: %v", name, diags)
	}

	return list
}

func TestAppClientResourceDataFromDomain_EmptyUrlListsRoundTrip(t *testing.T) {
	testCases := []struct {
		name         string
		configUrls   []string
		expectedNull bool
	}{
		{name: "empty list in config stays an empty list", configUrls: []string{}, expectedNull: false},
		{name: "unset in config stays null", configUrls: nil, expectedNull: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			config := AppClientResourceModel{
				Name:         types.StringValue("my-app"),
				Type:         types.StringValue("frontend"),
				Scopes:       []string{"openid"},
				CallbackUrls: tc.configUrls,
				LogoutUrls:   tc.configUrls,
			}

			var request central_cognito.AppClient
			config.toDomain(&request)

			// The remote answers with empty lists for both an empty list and an unset attribute.
			remote := request
			remote.CallbackUrls = []string{}
			remote.LogoutUrls = []string{}

			var created AppClientResourceModel
			appClientResourceDataFromDomain(remote, config, &created)

			var refreshed AppClientResourceModel
			appClientResourceDataFromDomain(remote, created, &refreshed)

			for step, model := range map[string]AppClientResourceModel{"create": created, "read": refreshed} {
				for _, attribute := range []string{"callback_urls", "logout_urls"} {
					list := appClientStateList(t, model, attribute)
					if list.IsNull() != tc.expectedNull {
						t.Errorf("%s: expected %s null=%v, got %s", step, attribute, tc.expectedNull, list)
					}
					if !list.IsNull() && len(list.Elements()) != 0 {
						t.Errorf("%s: expected %s to be empty, got %s", step, attribute, list)
					}
				}
			}
		})
	}
}

func TestAppClientResourceDataFromDomain_ImportGivesNullForEmptyUrlLists(t *testing.T) {
	remote := central_cognito.AppClient{
		Name:         "my-app",
		Type:         "frontend",
		Scopes:       []string{"openid"},
		CallbackUrls: []string{},
		LogoutUrls:   []string{},
	}

	var imported AppClientResourceModel
	appClientResourceDataFromDomain(remote, AppClientResourceModel{}, &imported)

	if imported.CallbackUrls != nil {
		t.Errorf("expected callback_urls to be null, got %v", imported.CallbackUrls)
	}
	if imported.LogoutUrls != nil {
		t.Errorf("expected logout_urls to be null, got %v", imported.LogoutUrls)
	}
}

func TestAppClientResourceDataFromDomain_UsesRemoteUrlsWhenSet(t *testing.T) {
	remote := central_cognito.AppClient{
		Name:         "my-app",
		Type:         "frontend",
		CallbackUrls: []string{"https://example.com/callback"},
		LogoutUrls:   []string{"https://example.com/logout"},
	}

	var state AppClientResourceModel
	appClientResourceDataFromDomain(remote, AppClientResourceModel{LogoutUrls: []string{}}, &state)

	if len(state.CallbackUrls) != 1 || state.CallbackUrls[0] != "https://example.com/callback" {
		t.Errorf("expected callback_urls from remote, got %v", state.CallbackUrls)
	}
	if len(state.LogoutUrls) != 1 || state.LogoutUrls[0] != "https://example.com/logout" {
		t.Errorf("expected logout_urls from remote, got %v", state.LogoutUrls)
	}
}

func autoRotationObject(enabled bool, scheduleDays int64) types.Object {
	return types.ObjectValueMust(autoRotationAttributeTypes, map[string]attr.Value{
		"enabled":       types.BoolValue(enabled),
		"schedule_days": types.Int64Value(scheduleDays),
	})
}

func TestAutoRotationFromDomain_ReadsTheRemoteRotation(t *testing.T) {
	remote := &central_cognito.AutoRotation{Enabled: true, Schedule: "rate(90 days)"}

	rotation, diags := autoRotationFromDomain(remote, types.ObjectNull(autoRotationAttributeTypes))

	if diags.HasError() {
		t.Fatalf("unexpected error: %v", diags)
	}
	if !rotation.Equal(autoRotationObject(true, 90)) {
		t.Errorf("expected rotation every 90 days, got %v", rotation)
	}
}

func TestAutoRotationFromDomain_IsNullForAClientWithoutRotation(t *testing.T) {
	rotation, _ := autoRotationFromDomain(nil, types.ObjectNull(autoRotationAttributeTypes))

	if !rotation.IsNull() {
		t.Errorf("expected no rotation, got %v", rotation)
	}
}

// A client created with rotation turned off has no secret in Secrets Manager, so the remote has no rotation
func TestAutoRotationFromDomain_KeepsARotationThatIsTurnedOff(t *testing.T) {
	prior := autoRotationObject(false, 30)

	rotation, _ := autoRotationFromDomain(nil, prior)

	if !rotation.Equal(prior) {
		t.Errorf("expected the rotation to stay turned off, got %v", rotation)
	}
}

func TestAutoRotationFromDomain_DropsARotationThatIsNoLongerThere(t *testing.T) {
	rotation, _ := autoRotationFromDomain(nil, autoRotationObject(true, 30))

	if !rotation.IsNull() {
		t.Errorf("expected no rotation, got %v", rotation)
	}
}

func TestAutoRotationToDomain_SendsNothingWhenUnsetOrUnknown(t *testing.T) {
	for _, rotation := range []types.Object{
		types.ObjectNull(autoRotationAttributeTypes),
		types.ObjectUnknown(autoRotationAttributeTypes),
	} {
		domain, diags := autoRotationToDomain(context.Background(), rotation)
		if diags.HasError() {
			t.Fatalf("unexpected error: %v", diags)
		}
		if domain != nil {
			t.Errorf("expected no rotation to be sent for %v, got %+v", rotation, domain)
		}
	}
}

func TestAutoRotationFromDomain_ReadsASingleDay(t *testing.T) {
	rotation, diags := autoRotationFromDomain(
		&central_cognito.AutoRotation{Enabled: true, Schedule: "rate(1 day)"},
		types.ObjectNull(autoRotationAttributeTypes),
	)

	if diags.HasError() {
		t.Fatalf("unexpected error: %v", diags)
	}
	if !rotation.Equal(autoRotationObject(true, 1)) {
		t.Errorf("expected rotation every day, got %v", rotation)
	}
}

// Only days can be set in Terraform, so a schedule set outside it in hours or cron warns and leaves out the days
func TestAutoRotationFromDomain_WarnsAndLeavesOutTheDaysOnAScheduleThatIsNotInDays(t *testing.T) {
	prior := autoRotationObject(true, 30)
	expected := types.ObjectValueMust(autoRotationAttributeTypes, map[string]attr.Value{
		"enabled":       types.BoolValue(true),
		"schedule_days": types.Int64Null(),
	})

	for _, schedule := range []string{"rate(12 hours)", "cron(0 8 1 * ? *)", ""} {
		rotation, diags := autoRotationFromDomain(
			&central_cognito.AutoRotation{Enabled: true, Schedule: schedule},
			prior,
		)

		if diags.HasError() {
			t.Errorf("expected no error for %q, got %v", schedule, diags)
		}
		if diags.WarningsCount() != 1 {
			t.Errorf("expected a warning for %q, got %v", schedule, diags)
		}
		if !rotation.Equal(expected) {
			t.Errorf("expected no days for %q, got %v", schedule, rotation)
		}
	}
}

func TestAutoRotationFromDomain_IsNullOnAScheduleThatIsNotInDaysWithoutAKnownPrior(t *testing.T) {
	for _, prior := range []types.Object{types.ObjectNull(autoRotationAttributeTypes), types.ObjectUnknown(autoRotationAttributeTypes)} {
		rotation, diags := autoRotationFromDomain(&central_cognito.AutoRotation{Enabled: true, Schedule: "rate(12 hours)"}, prior)

		if diags.HasError() {
			t.Errorf("unexpected error: %v", diags)
		}
		if !rotation.IsNull() || !rotation.Type(context.Background()).Equal(types.ObjectType{AttrTypes: autoRotationAttributeTypes}) {
			t.Errorf("expected a typed null, got %v", rotation)
		}
	}
}

func TestScheduleFromDays_UsesTheSingularForOneDay(t *testing.T) {
	if schedule := scheduleFromDays(1); schedule != "rate(1 day)" {
		t.Errorf("expected rate(1 day), got %s", schedule)
	}
	if schedule := scheduleFromDays(30); schedule != "rate(30 days)" {
		t.Errorf("expected rate(30 days), got %s", schedule)
	}
}

func TestAutoRotationToDomain_SendsTheRotation(t *testing.T) {
	domain, diags := autoRotationToDomain(context.Background(), autoRotationObject(false, 7))
	if diags.HasError() {
		t.Fatalf("unexpected error: %v", diags)
	}

	if domain == nil || *domain != (central_cognito.AutoRotation{Enabled: false, Schedule: "rate(7 days)"}) {
		t.Errorf("expected rotation turned off every 7 days, got %+v", domain)
	}
}

// planWithRotation returns a plan with only the rotation set
func planWithRotation(t *testing.T, rotation types.Object) tfsdk.Plan {
	t.Helper()
	ctx := context.Background()

	var schemaResponse fwresource.SchemaResponse
	(&AppClientResource{}).Schema(ctx, fwresource.SchemaRequest{}, &schemaResponse)

	plan := tfsdk.Plan{
		Schema: schemaResponse.Schema,
		Raw:    tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(ctx), nil),
	}
	if diags := plan.Set(ctx, &AppClientResourceModel{AutoRotation: rotation}); diags.HasError() {
		t.Fatalf("unexpected error setting plan: %v", diags)
	}

	return plan
}

func TestClientSecretArnModifier(t *testing.T) {
	arn := types.StringValue("arn:aws:secretsmanager:eu-west-1:123456789012:secret:cognito-idp!cid-AbCdEf")

	testCases := []struct {
		name     string
		state    types.String
		rotation types.Object
		expected types.String
	}{
		{"keeps the ARN once it is set", arn, autoRotationObject(false, 30), arn},
		{"is unknown when rotation is turned on", types.StringNull(), autoRotationObject(true, 30), types.StringUnknown()},
		{"is unknown when the rotation is unknown", types.StringNull(), types.ObjectUnknown(autoRotationAttributeTypes), types.StringUnknown()},
		{"stays null when rotation is turned off", types.StringNull(), autoRotationObject(false, 30), types.StringNull()},
		{"stays null without rotation", types.StringNull(), types.ObjectNull(autoRotationAttributeTypes), types.StringNull()},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			request := planmodifier.StringRequest{
				Path:       path.Root("client_secret_arn"),
				Plan:       planWithRotation(t, tc.rotation),
				StateValue: tc.state,
				PlanValue:  types.StringUnknown(),
			}
			response := planmodifier.StringResponse{PlanValue: request.PlanValue}

			clientSecretArnModifier{}.PlanModifyString(context.Background(), request, &response)

			if response.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", response.Diagnostics)
			}
			if !response.PlanValue.Equal(tc.expected) {
				t.Errorf("expected %v, got %v", tc.expected, response.PlanValue)
			}
		})
	}
}

func TestAppClientValidateConfig_RejectsRotationOnAClientWithoutASecret(t *testing.T) {
	ctx := context.Background()

	var schemaResponse fwresource.SchemaResponse
	(&AppClientResource{}).Schema(ctx, fwresource.SchemaRequest{}, &schemaResponse)

	testCases := []struct {
		name          string
		clientType    string
		generate      types.Bool
		rotation      types.Object
		expectedError bool
	}{
		{"frontend with rotation on", "frontend", types.BoolNull(), autoRotationObject(true, 30), true},
		{"backend with generate_secret off", "backend", types.BoolValue(false), autoRotationObject(true, 30), true},
		{"frontend with generate_secret on", "frontend", types.BoolValue(true), autoRotationObject(true, 30), false},
		{"backend with rotation on", "backend", types.BoolNull(), autoRotationObject(true, 30), false},
		{"frontend with rotation off", "frontend", types.BoolNull(), autoRotationObject(false, 30), false},
		{"frontend without rotation", "frontend", types.BoolNull(), types.ObjectNull(autoRotationAttributeTypes), false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// A State has a Set, so it fills the raw value of the config
			state := tfsdk.State{
				Schema: schemaResponse.Schema,
				Raw:    tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(ctx), nil),
			}
			model := &AppClientResourceModel{
				Type:           types.StringValue(tc.clientType),
				GenerateSecret: tc.generate,
				AutoRotation:   tc.rotation,
			}
			if diags := state.Set(ctx, model); diags.HasError() {
				t.Fatalf("unexpected error setting config: %v", diags)
			}
			config := tfsdk.Config{Schema: state.Schema, Raw: state.Raw}

			var response fwresource.ValidateConfigResponse
			(&AppClientResource{}).ValidateConfig(ctx, fwresource.ValidateConfigRequest{Config: config}, &response)

			if response.Diagnostics.HasError() != tc.expectedError {
				t.Errorf("expected error %v, got %v", tc.expectedError, response.Diagnostics)
			}
		})
	}
}

func TestAppClientModifyPlan_WarnsWhenRotationIsOnAndTheBlockIsGone(t *testing.T) {
	ctx := context.Background()

	var schemaResponse fwresource.SchemaResponse
	(&AppClientResource{}).Schema(ctx, fwresource.SchemaRequest{}, &schemaResponse)

	withModel := func(model AppClientResourceModel) tfsdk.State {
		state := tfsdk.State{
			Schema: schemaResponse.Schema,
			Raw:    tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(ctx), nil),
		}
		if diags := state.Set(ctx, &model); diags.HasError() {
			t.Fatalf("unexpected error setting state: %v", diags)
		}

		return state
	}
	noModel := tfsdk.State{
		Schema: schemaResponse.Schema,
		Raw:    tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(ctx), nil),
	}
	none := types.ObjectNull(autoRotationAttributeTypes)

	testCases := []struct {
		name            string
		state           tfsdk.State
		config          tfsdk.State
		expectedWarning bool
		replaced        bool
	}{
		{"rotation on, block gone", withModel(AppClientResourceModel{AutoRotation: autoRotationObject(true, 30)}), withModel(AppClientResourceModel{AutoRotation: none}), true, false},
		{"rotation off, block gone", withModel(AppClientResourceModel{AutoRotation: autoRotationObject(false, 30)}), withModel(AppClientResourceModel{AutoRotation: none}), false, false},
		{"rotation on, block kept", withModel(AppClientResourceModel{AutoRotation: autoRotationObject(true, 30)}), withModel(AppClientResourceModel{AutoRotation: autoRotationObject(true, 30)}), false, false},
		{"rotation on, turned off in the block", withModel(AppClientResourceModel{AutoRotation: autoRotationObject(true, 30)}), withModel(AppClientResourceModel{AutoRotation: autoRotationObject(false, 30)}), false, false},
		{"no rotation at all", withModel(AppClientResourceModel{AutoRotation: none}), withModel(AppClientResourceModel{AutoRotation: none}), false, false},
		{"client is created", noModel, withModel(AppClientResourceModel{AutoRotation: none}), false, false},
		{"rotation on, block gone, client replaced", withModel(AppClientResourceModel{Type: types.StringValue("frontend"), AutoRotation: autoRotationObject(true, 30)}), withModel(AppClientResourceModel{Type: types.StringValue("backend"), AutoRotation: none}), true, true},
		{"rotation on, block gone, client replaced by one with no secret", withModel(AppClientResourceModel{Type: types.StringValue("backend"), AutoRotation: autoRotationObject(true, 30)}), withModel(AppClientResourceModel{Type: types.StringValue("frontend"), AutoRotation: none}), false, true},
		{"rotation off, block gone, client replaced", withModel(AppClientResourceModel{Type: types.StringValue("backend"), AutoRotation: autoRotationObject(false, 30)}), withModel(AppClientResourceModel{Type: types.StringValue("frontend"), AutoRotation: none}), false, true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			plan := tfsdk.Plan{Schema: schemaResponse.Schema, Raw: tc.config.Raw}
			request := fwresource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: schemaResponse.Schema, Raw: tc.config.Raw},
				State:  tc.state,
				Plan:   plan,
			}
			var response fwresource.ModifyPlanResponse

			(&AppClientResource{}).ModifyPlan(ctx, request, &response)

			if response.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", response.Diagnostics)
			}
			if got := response.Diagnostics.WarningsCount() == 1; got != tc.expectedWarning {
				t.Errorf("expected a warning: %v, got diagnostics %v", tc.expectedWarning, response.Diagnostics)
			}
			if tc.replaced && tc.expectedWarning && response.Diagnostics[0].Summary() != "The new client will not rotate its secret" {
				t.Errorf("expected the warning about the replaced client, got %q", response.Diagnostics[0].Summary())
			}
		})
	}
}
