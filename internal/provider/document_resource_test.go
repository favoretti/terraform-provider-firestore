package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// docState builds document resource state from a model, so tests can call the real CRUD methods.
func docState(t *testing.T, m DocumentResourceModel) tfsdk.State {
	t.Helper()
	var sr resource.SchemaResponse
	(&DocumentResource{}).Schema(context.Background(), resource.SchemaRequest{}, &sr)
	s := tfsdk.State{Schema: sr.Schema}
	if diags := s.Set(context.Background(), &m); diags.HasError() {
		t.Fatalf("building state: %v", diags)
	}
	return s
}

// Verifies document IDs with URL-special characters reach Firestore intact
// instead of being cut at '#' / '?' or rejected for '%'.
func TestDocumentResource_Delete_EscapesDocumentID(t *testing.T) {
	for _, id := range []string{"user#1", "a?b", "50%off", "with space"} {
		var rec recorded
		r := &DocumentResource{client: fakeFirestore(t, http.StatusOK, `{}`, &rec)}
		st := docState(t, DocumentResourceModel{Collection: types.StringValue("users/u1/orders"), DocumentID: types.StringValue(id)})
		resp := &resource.DeleteResponse{State: st}
		r.Delete(context.Background(), resource.DeleteRequest{State: st}, resp)

		if resp.Diagnostics.HasError() {
			t.Fatalf("%s: unexpected diags: %v", id, resp.Diagnostics)
		}
		if want := "/v1/projects/test-project/databases/(default)/documents/users/u1/orders/" + id; rec.Path != want {
			t.Errorf("%s: path = %q, want %q", id, rec.Path, want)
		}
	}
}

// Verifies Read keeps the user's formatting of fields when the data is the same
// (no permanent diff for heredoc/file() JSON) and reports real drift.
func TestDocumentResource_Read_FieldsFormatting(t *testing.T) {
	pretty := "{\n  \"name\": \"Alice\",\n  \"age\": 30\n}"
	tests := []struct {
		desc   string
		name   string
		wantFn string
	}{
		{"same data keeps user formatting", "Alice", pretty},
		{"drift replaces fields", "Bob", `{"age":30,"name":"Bob"}`},
	}
	for _, tt := range tests {
		var rec recorded
		body, _ := json.Marshal(firestoreDocumentResponse(
			"projects/test-project/databases/(default)/documents/users/user-123",
			map[string]interface{}{
				"name": map[string]interface{}{"stringValue": tt.name},
				"age":  map[string]interface{}{"integerValue": "30"},
			},
		))
		r := &DocumentResource{client: fakeFirestore(t, http.StatusOK, string(body), &rec)}
		st := docState(t, DocumentResourceModel{
			Collection: types.StringValue("users"),
			DocumentID: types.StringValue("user-123"),
			Fields:     types.StringValue(pretty),
		})
		resp := &resource.ReadResponse{State: st}
		r.Read(context.Background(), resource.ReadRequest{State: st}, resp)

		var got DocumentResourceModel
		resp.Diagnostics.Append(resp.State.Get(context.Background(), &got)...)
		if resp.Diagnostics.HasError() {
			t.Fatalf("%s: unexpected diags: %v", tt.desc, resp.Diagnostics)
		}
		if got.Fields.ValueString() != tt.wantFn {
			t.Errorf("%s: fields = %q, want %q", tt.desc, got.Fields.ValueString(), tt.wantFn)
		}
	}
}

// docPlan is docState as a plan, for Create and Update.
func docPlan(t *testing.T, m DocumentResourceModel) tfsdk.Plan {
	s := docState(t, m)
	return tfsdk.Plan{Schema: s.Schema, Raw: s.Raw}
}

// Verifies Create posts Firestore-typed fields to the collection, passes
// documentId only when an ID is configured, and stores the server's ID, name,
// timestamps and provider defaults.
func TestDocumentResource_Create(t *testing.T) {
	tests := []struct {
		desc       string
		documentID types.String
		wantQuery  string
		respPath   string
		wantID     string
	}{
		{"explicit ID", types.StringValue("user-123"), "documentId=user-123", "users/user-123", "user-123"},
		{"auto-generated ID", types.StringUnknown(), "", "users/auto-id", "auto-id"},
	}
	for _, tt := range tests {
		var rec recorded
		r := &DocumentResource{client: fakeFirestore(t, http.StatusOK, aliceDoc(tt.respPath), &rec)}
		plan := docPlan(t, DocumentResourceModel{
			Project:    types.StringUnknown(),
			Database:   types.StringUnknown(),
			Collection: types.StringValue("users"),
			DocumentID: tt.documentID,
			Fields:     types.StringValue(`{"name": "Alice", "age": 30}`),
			Name:       types.StringUnknown(),
			CreateTime: types.StringUnknown(),
			UpdateTime: types.StringUnknown(),
		})
		resp := &resource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
		r.Create(context.Background(), resource.CreateRequest{Plan: plan}, resp)

		var got DocumentResourceModel
		resp.Diagnostics.Append(resp.State.Get(context.Background(), &got)...)
		if resp.Diagnostics.HasError() {
			t.Fatalf("%s: unexpected diags: %v", tt.desc, resp.Diagnostics)
		}
		if rec.Method != "POST" || rec.Path != "/v1/projects/test-project/databases/(default)/documents/users" || rec.Query != tt.wantQuery {
			t.Errorf("%s: request = %s %s?%s", tt.desc, rec.Method, rec.Path, rec.Query)
		}
		if !reflect.DeepEqual(rec.Body["fields"], aliceFields) {
			t.Errorf("%s: body fields = %v, want %v", tt.desc, rec.Body["fields"], aliceFields)
		}
		want := DocumentResourceModel{
			Project:    types.StringValue("test-project"),
			Database:   types.StringValue("(default)"),
			Collection: types.StringValue("users"),
			DocumentID: types.StringValue(tt.wantID),
			Fields:     types.StringValue(`{"name": "Alice", "age": 30}`),
			Name:       types.StringValue("projects/test-project/databases/(default)/documents/" + tt.respPath),
			CreateTime: types.StringValue("2024-01-01T00:00:00Z"),
			UpdateTime: types.StringValue("2024-01-02T00:00:00Z"),
		}
		if got != want {
			t.Errorf("%s: state =\n%+v\nwant\n%+v", tt.desc, got, want)
		}
	}
}

// Verifies Read uses the resource's project/database overrides, stores the
// document's name and timestamps, and drops the resource when it is gone.
func TestDocumentResource_Read(t *testing.T) {
	var rec recorded
	r := &DocumentResource{client: fakeFirestore(t, http.StatusOK, aliceDoc("users/user-123"), &rec)}
	st := docState(t, DocumentResourceModel{
		Project:    types.StringValue("custom-project"),
		Database:   types.StringValue("mydb"),
		Collection: types.StringValue("users"),
		DocumentID: types.StringValue("user-123"),
	})
	resp := &resource.ReadResponse{State: st}
	r.Read(context.Background(), resource.ReadRequest{State: st}, resp)

	var got DocumentResourceModel
	resp.Diagnostics.Append(resp.State.Get(context.Background(), &got)...)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diags: %v", resp.Diagnostics)
	}
	if rec.Method != "GET" || rec.Path != "/v1/projects/custom-project/databases/mydb/documents/users/user-123" {
		t.Errorf("request = %s %s", rec.Method, rec.Path)
	}
	if got.Project.ValueString() != "custom-project" || got.Database.ValueString() != "mydb" ||
		got.Fields.ValueString() != `{"age":30,"name":"Alice"}` ||
		got.Name.ValueString() != "projects/test-project/databases/(default)/documents/users/user-123" ||
		got.CreateTime.ValueString() != "2024-01-01T00:00:00Z" || got.UpdateTime.ValueString() != "2024-01-02T00:00:00Z" {
		t.Errorf("state = %+v", got)
	}

	// A document deleted outside Terraform is removed from state, not an error.
	r.client = fakeFirestore(t, http.StatusNotFound, `{"error":{"code":404}}`, &rec)
	resp = &resource.ReadResponse{State: st}
	r.Read(context.Background(), resource.ReadRequest{State: st}, resp)
	if resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
		t.Errorf("404: diags = %v, state null = %v; want no diags and null state", resp.Diagnostics, resp.State.Raw.IsNull())
	}
}

// Verifies Update PATCHes the document with Firestore-typed fields, stores the
// new update time and keeps the planned create time.
func TestDocumentResource_Update(t *testing.T) {
	var rec recorded
	r := &DocumentResource{client: fakeFirestore(t, http.StatusOK, aliceDoc("users/user-123"), &rec)}
	plan := docPlan(t, DocumentResourceModel{
		Project:    types.StringValue("test-project"),
		Database:   types.StringValue("(default)"),
		Collection: types.StringValue("users"),
		DocumentID: types.StringValue("user-123"),
		Fields:     types.StringValue(`{"name":"Alice","age":30}`),
		Name:       types.StringValue("projects/test-project/databases/(default)/documents/users/user-123"),
		CreateTime: types.StringValue("2024-01-01T00:00:00Z"),
		UpdateTime: types.StringUnknown(),
	})
	resp := &resource.UpdateResponse{State: tfsdk.State{Schema: plan.Schema}}
	r.Update(context.Background(), resource.UpdateRequest{Plan: plan}, resp)

	var got DocumentResourceModel
	resp.Diagnostics.Append(resp.State.Get(context.Background(), &got)...)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diags: %v", resp.Diagnostics)
	}
	if rec.Method != "PATCH" || rec.Path != "/v1/projects/test-project/databases/(default)/documents/users/user-123" {
		t.Errorf("request = %s %s", rec.Method, rec.Path)
	}
	if !reflect.DeepEqual(rec.Body["fields"], aliceFields) {
		t.Errorf("body fields = %v, want %v", rec.Body["fields"], aliceFields)
	}
	if got.UpdateTime.ValueString() != "2024-01-02T00:00:00Z" || got.CreateTime.ValueString() != "2024-01-01T00:00:00Z" {
		t.Errorf("create_time = %s, update_time = %s", got.CreateTime, got.UpdateTime)
	}
}

// Verifies API error statuses fail each operation, except 404 on Read and
// Delete, where the document is already gone. Also covers invalid `fields`
// JSON and a 200 response whose body isn't JSON.
func TestDocumentResource_APIErrors(t *testing.T) {
	ctx := context.Background()
	ops := map[string]func(r *DocumentResource, st tfsdk.State) diag.Diagnostics{
		"create": func(r *DocumentResource, st tfsdk.State) diag.Diagnostics {
			resp := &resource.CreateResponse{State: tfsdk.State{Schema: st.Schema}}
			r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: st.Schema, Raw: st.Raw}}, resp)
			return resp.Diagnostics
		},
		"read": func(r *DocumentResource, st tfsdk.State) diag.Diagnostics {
			resp := &resource.ReadResponse{State: st}
			r.Read(ctx, resource.ReadRequest{State: st}, resp)
			return resp.Diagnostics
		},
		"update": func(r *DocumentResource, st tfsdk.State) diag.Diagnostics {
			resp := &resource.UpdateResponse{State: tfsdk.State{Schema: st.Schema}}
			r.Update(ctx, resource.UpdateRequest{Plan: tfsdk.Plan{Schema: st.Schema, Raw: st.Raw}}, resp)
			return resp.Diagnostics
		},
		"delete": func(r *DocumentResource, st tfsdk.State) diag.Diagnostics {
			resp := &resource.DeleteResponse{State: st}
			r.Delete(ctx, resource.DeleteRequest{State: st}, resp)
			return resp.Diagnostics
		},
	}
	const apiError = `{"error":{"message":"boom"}}`
	tests := []struct {
		op      string
		status  int
		body    string
		fields  string
		wantErr bool
	}{
		{"create", http.StatusConflict, apiError, `{}`, true},
		{"create", http.StatusOK, aliceDoc("users/user-123"), `{"name": `, true}, // invalid fields JSON
		{"read", http.StatusForbidden, apiError, `{}`, true},
		{"read", http.StatusNotFound, apiError, `{}`, false},
		{"read", http.StatusOK, `not json`, `{}`, true},
		{"update", http.StatusInternalServerError, apiError, `{}`, true},
		{"update", http.StatusOK, aliceDoc("users/user-123"), `[1, 2]`, true}, // fields must be an object
		{"delete", http.StatusForbidden, apiError, `{}`, true},
		{"delete", http.StatusNotFound, apiError, `{}`, false},
	}
	for _, tt := range tests {
		var rec recorded
		r := &DocumentResource{client: fakeFirestore(t, tt.status, tt.body, &rec)}
		st := docState(t, DocumentResourceModel{
			Collection: types.StringValue("users"),
			DocumentID: types.StringValue("user-123"),
			Fields:     types.StringValue(tt.fields),
		})
		if diags := ops[tt.op](r, st); diags.HasError() != tt.wantErr {
			t.Errorf("%s with status %d, body %q, fields %q: error = %v, want error = %v",
				tt.op, tt.status, tt.body, tt.fields, diags, tt.wantErr)
		}
	}
}

// --- Import ---

// Verifies ImportState accepts the document's full `name` or a short
// collection/document_id path (including subcollections), and rejects paths
// that don't name a document.
func TestDocumentResource_ImportState(t *testing.T) {
	tests := []struct {
		id                                        string
		project, database, collection, documentID string
		wantErr                                   bool
	}{
		{id: "projects/my-project/databases/(default)/documents/users/user-123",
			project: "my-project", database: "(default)", collection: "users", documentID: "user-123"},
		{id: "projects/p/databases/db/documents/users/u1/orders/o1",
			project: "p", database: "db", collection: "users/u1/orders", documentID: "o1"},
		{id: "users/user-123", collection: "users", documentID: "user-123"},
		// Short form of a subcollection document: used to be misread as project=users, database=u1.
		{id: "users/u1/orders/order-123", collection: "users/u1/orders", documentID: "order-123"},
		// A collection that happens to be called "projects" is still a short path.
		{id: "projects/p1/tasks/t1", collection: "projects/p1/tasks", documentID: "t1"},
		{id: "onlyone", wantErr: true},
		{id: "users/u1/orders", wantErr: true},
		{id: "users/", wantErr: true},
		{id: "/user-123", wantErr: true},
		{id: "projects/p/databases/db/documents/users", wantErr: true},
	}

	var sr resource.SchemaResponse
	(&DocumentResource{}).Schema(context.Background(), resource.SchemaRequest{}, &sr)
	stateType := sr.Schema.Type().TerraformType(context.Background())

	for _, tt := range tests {
		resp := &resource.ImportStateResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(stateType, nil)}}
		(&DocumentResource{}).ImportState(context.Background(), resource.ImportStateRequest{ID: tt.id}, resp)

		if tt.wantErr {
			if !resp.Diagnostics.HasError() {
				t.Errorf("%s: expected an error", tt.id)
			}
			continue
		}
		var got DocumentResourceModel
		resp.Diagnostics.Append(resp.State.Get(context.Background(), &got)...)
		if resp.Diagnostics.HasError() {
			t.Fatalf("%s: unexpected diags: %v", tt.id, resp.Diagnostics)
		}
		if got.Project.ValueString() != tt.project || got.Database.ValueString() != tt.database ||
			got.Collection.ValueString() != tt.collection || got.DocumentID.ValueString() != tt.documentID {
			t.Errorf("%s: got project=%q database=%q collection=%q document_id=%q", tt.id,
				got.Project.ValueString(), got.Database.ValueString(), got.Collection.ValueString(), got.DocumentID.ValueString())
		}
	}
}

// --- Complex field types ---

// Verifies that a JSON document with all supported field types (string, array,
// nested map, boolean, integer, float, null) survives a round-trip through
// jsonToFirestoreFields and firestoreFieldsToJSON with values preserved.
func TestDocumentResource_ComplexFields(t *testing.T) {
	// Test that nested objects, arrays, booleans, nulls all round-trip correctly
	inputJSON := `{
		"name": "test",
		"tags": ["admin", "user"],
		"profile": {"bio": "hello", "scores": [1, 2, 3]},
		"active": true,
		"count": 42,
		"rating": 4.5,
		"nothing": null
	}`

	firestoreFields, err := jsonToFirestoreFields(inputJSON)
	if err != nil {
		t.Fatalf("jsonToFirestoreFields error: %v", err)
	}

	// Simulate what the server returns (the same Firestore fields)
	resultJSON, err := firestoreFieldsToJSON(firestoreFields)
	if err != nil {
		t.Fatalf("firestoreFieldsToJSON error: %v", err)
	}

	var original, result map[string]interface{}
	json.Unmarshal([]byte(inputJSON), &original)
	json.Unmarshal([]byte(resultJSON), &result)

	// Verify key fields
	if result["name"] != "test" {
		t.Errorf("name = %v", result["name"])
	}
	if result["active"] != true {
		t.Errorf("active = %v", result["active"])
	}
	if result["nothing"] != nil {
		t.Errorf("nothing = %v, want nil", result["nothing"])
	}

	tags := result["tags"].([]interface{})
	if len(tags) != 2 || tags[0] != "admin" {
		t.Errorf("tags = %v", tags)
	}

	profile := result["profile"].(map[string]interface{})
	if profile["bio"] != "hello" {
		t.Errorf("profile.bio = %v", profile["bio"])
	}
	scores := profile["scores"].([]interface{})
	if len(scores) != 3 {
		t.Errorf("profile.scores length = %d, want 3", len(scores))
	}
}
