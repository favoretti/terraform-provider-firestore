package provider

import (
	"context"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Verifies the firestore_document data source reads collection/document_id
// (honouring project/database overrides and subcollections), stores the
// document, and fails when the document is missing or the API errors.
func TestDocumentDataSource_Read(t *testing.T) {
	tests := []struct {
		desc                          string
		status                        int
		project, database, collection string
		wantPath                      string
		wantErr                       string
	}{
		{"provider defaults", http.StatusOK, "", "", "users",
			"/v1/projects/test-project/databases/(default)/documents/users/user-123", ""},
		{"overrides and subcollection", http.StatusOK, "custom-project", "mydb", "users/u1/orders",
			"/v1/projects/custom-project/databases/mydb/documents/users/u1/orders/user-123", ""},
		{"missing document", http.StatusNotFound, "", "", "users", "", "Document not found"},
		{"API error", http.StatusForbidden, "", "", "users", "", "Error reading document"},
	}

	var sr datasource.SchemaResponse
	(&DocumentDataSource{}).Schema(context.Background(), datasource.SchemaRequest{}, &sr)

	for _, tt := range tests {
		var rec recorded
		d := &DocumentDataSource{client: fakeFirestore(t, tt.status, aliceDoc("users/user-123"), &rec)}
		m := DocumentDataSourceModel{Collection: types.StringValue(tt.collection), DocumentID: types.StringValue("user-123")}
		if tt.project != "" {
			m.Project, m.Database = types.StringValue(tt.project), types.StringValue(tt.database)
		}
		cfg := tfsdk.State{Schema: sr.Schema}
		if diags := cfg.Set(context.Background(), &m); diags.HasError() {
			t.Fatalf("%s: building config: %v", tt.desc, diags)
		}
		resp := &datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema}}
		d.Read(context.Background(), datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: cfg.Raw}}, resp)

		if tt.wantErr != "" {
			if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != tt.wantErr {
				t.Errorf("%s: diags = %v, want error %q", tt.desc, resp.Diagnostics, tt.wantErr)
			}
			continue
		}
		var got DocumentDataSourceModel
		resp.Diagnostics.Append(resp.State.Get(context.Background(), &got)...)
		if resp.Diagnostics.HasError() {
			t.Fatalf("%s: unexpected diags: %v", tt.desc, resp.Diagnostics)
		}
		if rec.Method != "GET" || rec.Path != tt.wantPath {
			t.Errorf("%s: request = %s %s, want GET %s", tt.desc, rec.Method, rec.Path, tt.wantPath)
		}
		if got.Fields.ValueString() != `{"age":30,"name":"Alice"}` ||
			got.Name.ValueString() != "projects/test-project/databases/(default)/documents/users/user-123" ||
			got.CreateTime.ValueString() != "2024-01-01T00:00:00Z" || got.UpdateTime.ValueString() != "2024-01-02T00:00:00Z" {
			t.Errorf("%s: state = %+v", tt.desc, got)
		}
	}
}
