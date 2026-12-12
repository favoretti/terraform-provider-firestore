package provider

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &DocumentDataSource{}

type DocumentDataSource struct {
	client *FirestoreClient
}

type DocumentDataSourceModel struct {
	Project    types.String `tfsdk:"project"`
	Database   types.String `tfsdk:"database"`
	Collection types.String `tfsdk:"collection"`
	DocumentID types.String `tfsdk:"document_id"`
	Fields     types.String `tfsdk:"fields"`
	Name       types.String `tfsdk:"name"`
	CreateTime types.String `tfsdk:"create_time"`
	UpdateTime types.String `tfsdk:"update_time"`
}

func NewDocumentDataSource() datasource.DataSource {
	return &DocumentDataSource{}
}

func (d *DocumentDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_document"
}

func (d *DocumentDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Retrieves a single Firestore document.",
		Attributes: map[string]schema.Attribute{
			"project": schema.StringAttribute{
				Description: "The GCP project ID. Overrides the provider project.",
				Optional:    true,
			},
			"database": schema.StringAttribute{
				Description: "The Firestore database ID. Overrides the provider database.",
				Optional:    true,
			},
			"collection": schema.StringAttribute{
				Description: "The collection path (e.g., 'users' or 'users/123/orders').",
				Required:    true,
			},
			"document_id": schema.StringAttribute{
				Description: "The document ID to retrieve.",
				Required:    true,
			},
			"fields": schema.StringAttribute{
				Description: "JSON string of document fields.",
				Computed:    true,
			},
			"name": schema.StringAttribute{
				Description: "The full document resource name.",
				Computed:    true,
			},
			"create_time": schema.StringAttribute{
				Description: "The time the document was created.",
				Computed:    true,
			},
			"update_time": schema.StringAttribute{
				Description: "The time the document was last updated.",
				Computed:    true,
			},
		},
	}
}

func (d *DocumentDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*FirestoreClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *FirestoreClient, got: %T", req.ProviderData),
		)
		return
	}

	d.client = client
}

func (d *DocumentDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data DocumentDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	project, database := d.client.target(data.Project, data.Database)

	var doc FirestoreDocument
	reqURL := documentsURL(project, database, data.Collection.ValueString(), data.DocumentID.ValueString())
	status, err := d.client.do(ctx, http.MethodGet, reqURL, nil, &doc)
	if status == http.StatusNotFound {
		resp.Diagnostics.AddError(
			"Document not found",
			fmt.Sprintf("Document %s/%s not found in project %s, database %s",
				data.Collection.ValueString(), data.DocumentID.ValueString(), project, database),
		)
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

	data.Name = types.StringValue(doc.Name)
	data.Fields = types.StringValue(fieldsJSON)
	data.CreateTime = types.StringValue(doc.CreateTime)
	data.UpdateTime = types.StringValue(doc.UpdateTime)

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}
