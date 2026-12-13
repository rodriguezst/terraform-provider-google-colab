package provider

import (
	"context"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	api "google.golang.org/api/colaboratory/v1beta"
)

type fakeRuntimeClient struct {
	deleted   string
	deleteErr error
}

func (f *fakeRuntimeClient) Create(context.Context, string, string) (string, error) {
	return "runtimes/new", nil
}
func (f *fakeRuntimeClient) Get(context.Context, string) (*api.Runtime, error) {
	return nil, errors.New("connection failed")
}
func (f *fakeRuntimeClient) Delete(_ context.Context, id string) error {
	f.deleted = id
	return f.deleteErr
}

// The script is deliberately absent from the plan. Losing the config value
// would silently skip bootstrap and leave a paid VM without an agent.
func TestBootstrapRollback(t *testing.T) {
	for _, failDelete := range []bool{false, true} {
		ctx := t.Context()
		client := &fakeRuntimeClient{}
		if failDelete {
			client.deleteErr = errors.New("cleanup failed")
		}
		r := &runtimeResource{client: client}
		var schema resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &schema)
		model := runtimeModel{Spec: types.StringValue("GPU/T4/STANDARD"), ID: types.StringUnknown()}
		plan := tfsdk.Plan{Schema: schema.Schema}
		if diags := plan.Set(ctx, &model); diags.HasError() {
			t.Fatal(diags)
		}
		model.ID = types.StringNull()
		model.Script = types.StringValue("sensitive bootstrap")
		config := tfsdk.Plan{Schema: schema.Schema}
		if diags := config.Set(ctx, &model); diags.HasError() {
			t.Fatal(diags)
		}
		req := resource.CreateRequest{Plan: plan, Config: tfsdk.Config{Schema: schema.Schema, Raw: config.Raw}}
		resp := resource.CreateResponse{State: tfsdk.State{Schema: schema.Schema}}
		r.Create(ctx, req, &resp)
		if !resp.Diagnostics.HasError() || client.deleted != "runtimes/new" {
			t.Fatalf("expected rollback, got %v", resp.Diagnostics)
		}
		if failDelete {
			var state runtimeModel
			if diags := resp.State.Get(ctx, &state); diags.HasError() {
				t.Fatal(diags)
			}
			if state.ID.ValueString() != "runtimes/new" || !state.Script.IsNull() {
				t.Fatal("cleanup failure should retain ID without script")
			}
		} else if !resp.State.Raw.IsNull() {
			t.Fatal("deleted runtime should have no state")
		}
	}
}
