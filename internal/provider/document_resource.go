package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &DocumentResource{}
var _ resource.ResourceWithImportState = &DocumentResource{}

type DocumentResource struct {
	client *FirestoreClient
}

type DocumentResourceModel struct {
	Project    types.String `tfsdk:"project"`
	Database   types.String `tfsdk:"database"`
	Collection types.String `tfsdk:"collection"`
	DocumentID types.String `tfsdk:"document_id"`
	Fields     types.String `tfsdk:"fields"`
	Name       types.String `tfsdk:"name"`
	CreateTime types.String `tfsdk:"create_time"`
	UpdateTime types.String `tfsdk:"update_time"`
}

func NewDocumentResource() resource.Resource {
	return &DocumentResource{}
}

func (r *DocumentResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_document"
}

func (r *DocumentResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Firestore document.",
		Attributes: map[string]schema.Attribute{
			"project": schema.StringAttribute{
				Description: "The GCP project ID. Overrides the provider project.",
				Optional:    true,
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"database": schema.StringAttribute{
				Description: "The Firestore database ID. Overrides the provider database.",
				Optional:    true,
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"collection": schema.StringAttribute{
				Description: "The collection path (e.g., 'users' or 'users/123/orders').",
				Required:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"document_id": schema.StringAttribute{
				Description: "The document ID. If not provided, one will be auto-generated.",
				Optional:    true,
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"fields": schema.StringAttribute{
				Description: "JSON string of document fields.",
				Required:    true,
			},
			"name": schema.StringAttribute{
				Description: "The full document resource name.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"create_time": schema.StringAttribute{
				Description: "The time the document was created.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"update_time": schema.StringAttribute{
				Description: "The time the document was last updated.",
				Computed:    true,
			},
		},
	}
}

func (r *DocumentResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*FirestoreClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *FirestoreClient, got: %T", req.ProviderData),
		)
		return
	}

	r.client = client
}

func (r *DocumentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data DocumentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, database := r.client.target(data.Project, data.Database)

	firestoreFields, err := jsonToFirestoreFields(data.Fields.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid fields JSON", err.Error())
		return
	}

	reqURL := documentsURL(project, database, data.Collection.ValueString())
	if id := data.DocumentID.ValueString(); id != "" {
		reqURL += "?documentId=" + url.QueryEscape(id)
	}

	var doc FirestoreDocument
	if _, err := r.client.do(ctx, http.MethodPost, reqURL, map[string]interface{}{"fields": firestoreFields}, &doc); err != nil {
		resp.Diagnostics.AddError("Error creating document", err.Error())
		return
	}

	fieldsJSON, err := firestoreFieldsToJSON(doc.Fields)
	if err != nil {
		resp.Diagnostics.AddError("Error converting fields", err.Error())
		return
	}

	data.Project = types.StringValue(project)
	data.Database = types.StringValue(database)
	data.DocumentID = types.StringValue(extractDocumentID(doc.Name))
	data.Name = types.StringValue(doc.Name)
	if !sameJSON(data.Fields.ValueString(), fieldsJSON) {
		data.Fields = types.StringValue(fieldsJSON)
	}
	data.CreateTime = types.StringValue(doc.CreateTime)
	data.UpdateTime = types.StringValue(doc.UpdateTime)

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *DocumentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data DocumentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, database := r.client.target(data.Project, data.Database)

	var doc FirestoreDocument
	reqURL := documentsURL(project, database, data.Collection.ValueString(), data.DocumentID.ValueString())
	status, err := r.client.do(ctx, http.MethodGet, reqURL, nil, &doc)
	if status == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading document", err.Error())
		return
	}

	fieldsJSON, err := firestoreFieldsToJSON(doc.Fields)
	if err != nil {
		resp.Diagnostics.AddError("Error converting fields", err.Error())
		return
	}

	data.Project = types.StringValue(project)
	data.Database = types.StringValue(database)
	data.Name = types.StringValue(doc.Name)
	if !sameJSON(data.Fields.ValueString(), fieldsJSON) {
		data.Fields = types.StringValue(fieldsJSON)
	}
	data.CreateTime = types.StringValue(doc.CreateTime)
	data.UpdateTime = types.StringValue(doc.UpdateTime)

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *DocumentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data DocumentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, database := r.client.target(data.Project, data.Database)

	firestoreFields, err := jsonToFirestoreFields(data.Fields.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid fields JSON", err.Error())
		return
	}

	var doc FirestoreDocument
	reqURL := documentsURL(project, database, data.Collection.ValueString(), data.DocumentID.ValueString())
	if _, err := r.client.do(ctx, http.MethodPatch, reqURL, map[string]interface{}{"fields": firestoreFields}, &doc); err != nil {
		resp.Diagnostics.AddError("Error updating document", err.Error())
		return
	}

	fieldsJSON, err := firestoreFieldsToJSON(doc.Fields)
	if err != nil {
		resp.Diagnostics.AddError("Error converting fields", err.Error())
		return
	}

	data.Project = types.StringValue(project)
	data.Database = types.StringValue(database)
	data.Name = types.StringValue(doc.Name)
	if !sameJSON(data.Fields.ValueString(), fieldsJSON) {
		data.Fields = types.StringValue(fieldsJSON)
	}
	data.UpdateTime = types.StringValue(doc.UpdateTime)

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *DocumentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data DocumentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, database := r.client.target(data.Project, data.Database)

	reqURL := documentsURL(project, database, data.Collection.ValueString(), data.DocumentID.ValueString())
	// 404 means the document is already gone.
	if status, err := r.client.do(ctx, http.MethodDelete, reqURL, nil, nil); err != nil && status != http.StatusNotFound {
		resp.Diagnostics.AddError("Error deleting document", err.Error())
	}
}

func (r *DocumentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// Full form is the document's `name`: projects/P/databases/D/documents/collection.../document_id.
	// Anything else is collection.../document_id with provider defaults. Counting segments can't tell
	// the two apart, since both always have an even number of them.
	id := req.ID
	if p := strings.SplitN(id, "/", 6); len(p) == 6 && p[0] == "projects" && p[2] == "databases" && p[4] == "documents" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project"), p[1])...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("database"), p[3])...)
		id = p[5]
	}

	// A document path has an even number of segments: collection/doc[/collection/doc...].
	i := strings.LastIndex(id, "/")
	if i <= 0 || i == len(id)-1 || strings.Count(id, "/")%2 == 0 {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			"Import ID must be the document's full name (projects/PROJECT/databases/DATABASE/documents/COLLECTION/DOCUMENT_ID) "+
				"or COLLECTION/DOCUMENT_ID, where COLLECTION may be a subcollection path such as users/u1/orders. Got: "+req.ID,
		)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("collection"), id[:i])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("document_id"), id[i+1:])...)
}

// FirestoreDocument represents a Firestore document response
type FirestoreDocument struct {
	Name       string                 `json:"name"`
	Fields     map[string]interface{} `json:"fields"`
	CreateTime string                 `json:"createTime"`
	UpdateTime string                 `json:"updateTime"`
}

// documentsURL returns the REST URL of a path below the database's documents root.
// Each segment is escaped so IDs containing '#', '?' or '%' stay part of the path.
func documentsURL(project, database string, paths ...string) string {
	u := fmt.Sprintf("https://firestore.googleapis.com/v1/projects/%s/databases/%s/documents", project, database)
	for _, p := range paths {
		for _, seg := range strings.Split(p, "/") {
			u += "/" + url.PathEscape(seg)
		}
	}
	return u
}

// sameJSON reports whether two JSON strings hold the same data, ignoring formatting and key order.
func sameJSON(a, b string) bool {
	var x, y interface{}
	return json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
}

// extractDocumentID extracts the document ID from the full resource name
func extractDocumentID(name string) string {
	return name[strings.LastIndex(name, "/")+1:]
}

// decodeJSON is json.Unmarshal that keeps numbers as json.Number, so integers above 2^53
// keep every digit instead of being rounded to the nearest float64.
func decodeJSON(s string, v interface{}) error {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected data after the JSON value")
	}
	return nil
}

// jsonToFirestoreFields converts a JSON string to Firestore field format
func jsonToFirestoreFields(jsonStr string) (map[string]interface{}, error) {
	var data map[string]interface{}
	if err := decodeJSON(jsonStr, &data); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}

	fields := make(map[string]interface{})
	for k, v := range data {
		fields[k] = convertToFirestoreValue(v)
	}
	return fields, nil
}

// convertToFirestoreValue converts a Go value to Firestore value format
func convertToFirestoreValue(v interface{}) interface{} {
	if v == nil {
		return map[string]interface{}{"nullValue": nil}
	}

	switch val := v.(type) {
	case bool:
		return map[string]interface{}{"booleanValue": val}
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return map[string]interface{}{"integerValue": strconv.FormatInt(i, 10)}
		}
		f, _ := val.Float64() // out of float64 range gives ±Inf, which the request encoder then rejects
		return map[string]interface{}{"doubleValue": f}
	case float64:
		// Check if it's an integer
		if val == float64(int64(val)) {
			return map[string]interface{}{"integerValue": fmt.Sprintf("%d", int64(val))}
		}
		return map[string]interface{}{"doubleValue": val}
	case string:
		return map[string]interface{}{"stringValue": val}
	case []interface{}:
		values := make([]interface{}, len(val))
		for i, item := range val {
			values[i] = convertToFirestoreValue(item)
		}
		return map[string]interface{}{
			"arrayValue": map[string]interface{}{
				"values": values,
			},
		}
	case map[string]interface{}:
		fields := make(map[string]interface{})
		for k, v := range val {
			fields[k] = convertToFirestoreValue(v)
		}
		return map[string]interface{}{
			"mapValue": map[string]interface{}{
				"fields": fields,
			},
		}
	default:
		return map[string]interface{}{"stringValue": fmt.Sprintf("%v", val)}
	}
}

// firestoreFieldsToJSON converts Firestore fields to a JSON string
func firestoreFieldsToJSON(fields map[string]interface{}) (string, error) {
	data := convertFromFirestoreFields(fields)
	jsonBytes, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	return string(jsonBytes), nil
}

// convertFromFirestoreFields converts Firestore fields to Go map
func convertFromFirestoreFields(fields map[string]interface{}) map[string]interface{} {
	result := make(map[string]interface{})
	for k, v := range fields {
		result[k] = convertFromFirestoreValue(v)
	}
	return result
}

// convertFromFirestoreValue converts a Firestore value to Go value
func convertFromFirestoreValue(v interface{}) interface{} {
	if v == nil {
		return nil
	}

	val, ok := v.(map[string]interface{})
	if !ok {
		return v
	}

	if _, ok := val["nullValue"]; ok {
		return nil
	}
	if bv, ok := val["booleanValue"]; ok {
		return bv
	}
	if iv, ok := val["integerValue"]; ok {
		if s, ok := iv.(string); ok {
			var i int64
			fmt.Sscanf(s, "%d", &i)
			return i
		}
		return iv
	}
	if dv, ok := val["doubleValue"]; ok {
		return dv
	}
	if sv, ok := val["stringValue"]; ok {
		return sv
	}
	if av, ok := val["arrayValue"]; ok {
		if avMap, ok := av.(map[string]interface{}); ok {
			if values, ok := avMap["values"].([]interface{}); ok {
				result := make([]interface{}, len(values))
				for i, item := range values {
					result[i] = convertFromFirestoreValue(item)
				}
				return result
			}
		}
		return []interface{}{}
	}
	if mv, ok := val["mapValue"]; ok {
		if mvMap, ok := mv.(map[string]interface{}); ok {
			if fields, ok := mvMap["fields"].(map[string]interface{}); ok {
				return convertFromFirestoreFields(fields)
			}
		}
		return map[string]interface{}{}
	}
	if rv, ok := val["referenceValue"]; ok {
		return rv
	}
	if gv, ok := val["geoPointValue"]; ok {
		return gv
	}
	if tv, ok := val["timestampValue"]; ok {
		return tv
	}
	if bv, ok := val["bytesValue"]; ok {
		return bv
	}

	return val
}
