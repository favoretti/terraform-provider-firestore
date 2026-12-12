package provider

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// fakeServiceAccount parses as a service account key. Its private key is never
// used, because Configure only builds a token source and never fetches a token.
const fakeServiceAccount = `{"type":"service_account","project_id":"sa-project","private_key_id":"k1",` +
	`"private_key":"-----BEGIN PRIVATE KEY-----\nMIIB\n-----END PRIVATE KEY-----\n",` +
	`"client_email":"sa@sa-project.iam.gserviceaccount.com","client_id":"1",` +
	`"token_uri":"https://oauth2.googleapis.com/token"}`

// Verifies how Configure picks the project, database and credentials: provider
// config beats environment variables, credentials can be a file path or inline
// JSON, and the project falls back to the credentials file. Needs no network.
func TestProvider_Configure(t *testing.T) {
	credsFile := filepath.Join(t.TempDir(), "sa.json")
	if err := os.WriteFile(credsFile, []byte(fakeServiceAccount), 0o600); err != nil {
		t.Fatal(err)
	}
	noProject := strings.Replace(fakeServiceAccount, `"project_id":"sa-project",`, "", 1)

	tests := []struct {
		desc         string
		env          map[string]string
		cfg          FirestoreProviderModel
		wantProject  string
		wantDatabase string
		wantErr      string
	}{
		{desc: "config project and inline credentials",
			cfg:         FirestoreProviderModel{Project: types.StringValue("cfg-project"), Credentials: types.StringValue(fakeServiceAccount)},
			wantProject: "cfg-project", wantDatabase: "(default)"},
		{desc: "project from credentials file, database override",
			cfg:         FirestoreProviderModel{Credentials: types.StringValue(credsFile), Database: types.StringValue("mydb")},
			wantProject: "sa-project", wantDatabase: "mydb"},
		{desc: "environment when config is empty",
			env:         map[string]string{"GOOGLE_CLOUD_PROJECT": "env-project", "GOOGLE_CREDENTIALS": fakeServiceAccount},
			wantProject: "env-project", wantDatabase: "(default)"},
		{desc: "GOOGLE_PROJECT beats GOOGLE_CLOUD_PROJECT",
			env:         map[string]string{"GOOGLE_PROJECT": "first", "GOOGLE_CLOUD_PROJECT": "second", "GOOGLE_APPLICATION_CREDENTIALS": credsFile},
			wantProject: "first", wantDatabase: "(default)"},
		{desc: "config beats environment",
			env:         map[string]string{"GOOGLE_PROJECT": "env-project", "GOOGLE_CREDENTIALS": "not used"},
			cfg:         FirestoreProviderModel{Project: types.StringValue("cfg-project"), Credentials: types.StringValue(credsFile)},
			wantProject: "cfg-project", wantDatabase: "(default)"},
		{desc: "impersonation",
			cfg: FirestoreProviderModel{
				Credentials:               types.StringValue(fakeServiceAccount),
				ImpersonateServiceAccount: types.StringValue("target@sa-project.iam.gserviceaccount.com"),
			},
			wantProject: "sa-project", wantDatabase: "(default)"},
		{desc: "no project anywhere",
			cfg:     FirestoreProviderModel{Credentials: types.StringValue(noProject)},
			wantErr: "Missing project"},
		{desc: "invalid credentials",
			cfg:     FirestoreProviderModel{Credentials: types.StringValue("not json")},
			wantErr: "Unable to create credentials"},
	}

	ctx := context.Background()
	var sr provider.SchemaResponse
	(&FirestoreProvider{}).Schema(ctx, provider.SchemaRequest{}, &sr)

	for _, tt := range tests {
		for _, k := range []string{"GOOGLE_PROJECT", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CREDENTIALS",
			"GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT"} {
			t.Setenv(k, tt.env[k]) // empty string counts as unset
		}
		cfg := tfsdk.State{Schema: sr.Schema}
		if diags := cfg.Set(ctx, &tt.cfg); diags.HasError() {
			t.Fatalf("%s: building config: %v", tt.desc, diags)
		}
		resp := &provider.ConfigureResponse{}
		(&FirestoreProvider{}).Configure(ctx, provider.ConfigureRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: cfg.Raw}}, resp)

		if tt.wantErr != "" {
			if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != tt.wantErr {
				t.Errorf("%s: diags = %v, want error %q", tt.desc, resp.Diagnostics, tt.wantErr)
			}
			continue
		}
		if resp.Diagnostics.HasError() {
			t.Errorf("%s: unexpected diags: %v", tt.desc, resp.Diagnostics)
			continue
		}
		client, ok := resp.ResourceData.(*FirestoreClient)
		if !ok || resp.DataSourceData != resp.ResourceData {
			t.Errorf("%s: resource data = %T, data source data = %T; want the same *FirestoreClient", tt.desc, resp.ResourceData, resp.DataSourceData)
			continue
		}
		if client.Project != tt.wantProject || client.Database != tt.wantDatabase || client.HTTPClient == nil {
			t.Errorf("%s: project = %q, database = %q, http client set = %v; want %q, %q, true",
				tt.desc, client.Project, client.Database, client.HTTPClient != nil, tt.wantProject, tt.wantDatabase)
		}
	}
}

// Verifies the framework accepts every schema and the provider registers the
// expected type names, so a broken schema or a renamed resource fails here
// instead of in users' configs.
func TestProvider_Schemas(t *testing.T) {
	resp, err := providerserver.NewProtocol6(New("test")())().GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range resp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Errorf("schema error: %s: %s", d.Summary, d.Detail)
		}
	}
	if _, ok := resp.ResourceSchemas["firestore_document"]; !ok || len(resp.ResourceSchemas) != 1 {
		t.Errorf("got %d resources, want only firestore_document", len(resp.ResourceSchemas))
	}
	for _, name := range []string{"firestore_document", "firestore_documents"} {
		if _, ok := resp.DataSourceSchemas[name]; !ok {
			t.Errorf("data source %s is not registered", name)
		}
	}
	if len(resp.DataSourceSchemas) != 2 {
		t.Errorf("got %d data sources, want 2", len(resp.DataSourceSchemas))
	}
}
