package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/nsbno/terraform-provider-vy/internal/central_cognito"
	"os"
	"testing"
)

var testAccProvider, _ = convertProviderType(New("test")())

const testAcc_ProviderConfig = `
provider "vy" {
	environment = "test"
	deployment_service_environment = "test"
}

`

// testAccProtoV6ProviderFactories are used to instantiate a VyProvider during
// acceptance testing. The factory function will be invoked for every Terraform
// CLI command executed to create a VyProvider server to which the CLI can
// reattach.
var testAccProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"vy": providerserver.NewProtocol6WithError(testAccProvider),
}

// testAccFakeCognitoProviderFactories returns provider factories that talk to an in-memory
// Cognito service instead of the real one. The fake is shut down when the test ends.
func testAccFakeCognitoProviderFactories(t *testing.T) map[string]func() (tfprotov6.ProviderServer, error) {
	t.Helper()

	api := &central_cognito.FakeCentralCognitoAPI{
		AppClients:      map[string]central_cognito.AppClient{},
		ResourceServers: map[string]central_cognito.ResourceServer{},
	}
	server, client := api.Start()
	t.Cleanup(server.Close)

	return map[string]func() (tfprotov6.ProviderServer, error){
		"vy": providerserver.NewProtocol6WithError(&VyProvider{version: "test", cognitoClient: client}),
	}
}

func testAccPreCheck(t *testing.T) {
	// You can add code here to run prior to any test case execution, for example assertions
	// about the appropriate environment variables being set are common to see in a pre-check
	// function.

}

// testAccPreCheckRealServices skips tests that call Vy's real services and need AWS credentials.
// Set VY_ACC_REAL_SERVICES=1 to run them.
func testAccPreCheckRealServices(t *testing.T) {
	if os.Getenv("VY_ACC_REAL_SERVICES") == "" {
		t.Skip("Skipping: calls real Vy services. Set VY_ACC_REAL_SERVICES=1 to run it.")
	}
}
