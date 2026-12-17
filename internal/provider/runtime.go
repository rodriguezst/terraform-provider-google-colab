package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/rodriguezst/terraform-provider-google-colab/internal/colab"
	"github.com/rodriguezst/terraform-provider-google-colab/internal/jupyter"
	api "google.golang.org/api/colaboratory/v1beta"
)

type runtimeClient interface {
	Create(context.Context, string, string) (string, error)
	Get(context.Context, string) (*api.Runtime, error)
	Delete(context.Context, string) error
}

type runtimeResource struct{ client runtimeClient }

type runtimeModel struct {
	ID       types.String `tfsdk:"id"`
	Spec     types.String `tfsdk:"spec"`
	Version  types.String `tfsdk:"version"`
	Script   types.String `tfsdk:"startup_script_wo"`
	Revision types.String `tfsdk:"startup_revision"`
}

func (r *runtimeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_runtime"
}

func (r *runtimeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "An ephemeral Colab assignment. Destroying or replacing it discards the runtime filesystem.",
		Attributes: map[string]schema.Attribute{
			"id":                schema.StringAttribute{Computed: true, Description: "Assigned resource name, runtimes/tf-<uuid>."},
			"spec":              schema.StringAttribute{Required: true, PlanModifiers: replace, Description: "Exact eligible VARIANT/ACCELERATOR/SHAPE, e.g. GPU/T4/STANDARD."},
			"version":           schema.StringAttribute{Optional: true, PlanModifiers: replace, Description: "Colab image version. Omit to use the latest image."},
			"startup_script_wo": schema.StringAttribute{Optional: true, Sensitive: true, WriteOnly: true, Description: "Bash source to run once on creation via Jupyter. Requires Terraform 1.11+. Change startup_revision to rerun on a new VM."},
			"startup_revision":  schema.StringAttribute{Optional: true, PlanModifiers: replace, Description: "Changing this value replaces the runtime and reruns the write-only script."},
		},
	}
}

func (r *runtimeResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client = req.ProviderData.(*colab.Client)
	}
}

func (r *runtimeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var model runtimeModel
	var script types.String
	resp.Diagnostics.Append(req.Plan.Get(ctx, &model)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("startup_script_wo"), &script)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if script.IsUnknown() {
		resp.Diagnostics.AddError("Unknown startup script", "The startup script must be available at apply time.")
		return
	}

	createCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	name, err := r.client.Create(createCtx, model.Spec.ValueString(), model.Version.ValueString())
	if err != nil {
		if name != "" {
			model.ID = types.StringValue(name)
			resp.Diagnostics.Append(resp.State.Set(context.WithoutCancel(ctx), &model)...)
		}
		resp.Diagnostics.AddError("Cannot create Colab runtime", err.Error()+". If the request was interrupted, check Colab's active sessions before retrying.")
		return
	}
	model.ID = types.StringValue(name)
	if script.ValueString() != "" {
		if err := r.bootstrap(ctx, name, script.ValueString()); err != nil {
			// A canceled Terraform request must not prevent release of paid compute.
			cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), requestTimeout)
			defer stop()
			if cleanupErr := r.client.Delete(cleanupCtx, name); cleanupErr != nil {
				resp.Diagnostics.Append(resp.State.Set(cleanupCtx, &model)...)
				resp.Diagnostics.AddError("Startup and cleanup failed", fmt.Sprintf("%v. Could not release %s: %v. Check active sessions and release this runtime.", err, name, cleanupErr))
			} else {
				resp.Diagnostics.AddError("Startup failed, Colab runtime released", err.Error())
			}
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *runtimeResource) bootstrap(ctx context.Context, name, script string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	runtime, err := r.client.Get(ctx, name)
	if err != nil {
		return err
	}
	if runtime == nil {
		return errors.New("Colab runtime disappeared before startup")
	}
	return jupyter.Run(ctx, runtime.ConnectionInfo, script)
}

func (r *runtimeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state runtimeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	runtime, err := r.client.Get(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Cannot read Colab runtime", err.Error())
		return
	}
	if runtime == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.Spec = types.StringValue(colab.Spec(runtime.RuntimeSpec))
	if !state.Version.IsNull() && runtime.Version != "" {
		state.Version = types.StringValue(runtime.Version)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *runtimeResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Unsupported runtime update", "Colab assignments are immutable. Changes require replacement.")
}

func (r *runtimeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state runtimeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	if err := r.client.Delete(ctx, state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Cannot release Colab runtime", err.Error())
	}
}
