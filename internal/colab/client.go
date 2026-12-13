// Package colab manages assignments on the signed-in user's Colab account.
package colab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/oauth2"
	operations "google.golang.org/api/colaboratory/v1"
	api "google.golang.org/api/colaboratory/v1beta"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

type Client struct {
	api          *api.Service
	ops          *operations.Service
	pollInterval time.Duration
}

func New(ctx context.Context, token string) (*Client, error) {
	opts := []option.ClientOption{option.WithScopes(api.ColaboratoryScope)}
	if token != "" {
		opts = append(opts, option.WithTokenSource(oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})))
	}
	return newClient(ctx, opts...)
}

func newClient(ctx context.Context, opts ...option.ClientOption) (*Client, error) {
	service, err := api.NewService(ctx, opts...)
	if err != nil {
		return nil, err
	}
	ops, err := operations.NewService(ctx, opts...)
	if err != nil {
		return nil, err
	}
	return &Client{api: service, ops: ops, pollInterval: 3 * time.Second}, nil
}

func Spec(k *api.Key) string {
	return strings.TrimPrefix(k.Variant, "VARIANT_") + "/" + k.Accelerator + "/" + strings.TrimPrefix(k.Shape, "SHAPE_")
}

func (c *Client) eligible(ctx context.Context) (map[string]*api.Key, error) {
	list, err := c.api.Runtimespecs.List().Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("list Colab runtime specs: %w", err)
	}
	specs := make(map[string]*api.Key)
	for _, item := range list.RuntimeSpecs {
		if item != nil && item.Eligible && item.Key != nil {
			specs[Spec(item.Key)] = item.Key
		}
	}
	return specs, nil
}

func (c *Client) Account(ctx context.Context) (tier string, specs []string, err error) {
	sub, err := c.api.V1beta.GetSubscription("subscription").Context(ctx).Do()
	if err != nil {
		return "", nil, fmt.Errorf("read Colab subscription: %w", err)
	}
	eligible, err := c.eligible(ctx)
	if err != nil {
		return "", nil, err
	}
	return sub.Tier, specNames(eligible), nil
}

func specNames(keys map[string]*api.Key) []string {
	names := make([]string, 0, len(keys))
	for name := range keys {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Create returns an ID with an error only when Google accepted an operation
// whose result is still uncertain. Terraform can then retain the ID for cleanup.
func (c *Client) Create(ctx context.Context, spec, version string) (string, error) {
	keys, err := c.eligible(ctx)
	if err != nil {
		return "", err
	}
	key, ok := keys[spec]
	if !ok {
		return "", fmt.Errorf("spec %q is unavailable for this account. Eligible specs: %v", spec, specNames(keys))
	}

	// Each allocation gets a fresh name, even on a workspace restart. Never
	// bootstrap or adopt an existing runtime if the API reports a conflict.
	id := "tf-" + uuid.NewString()
	name := "runtimes/" + id
	body := &api.Runtime{RuntimeSpec: key, Version: version}
	requestID := uuid.NewString()
	var op *api.Operation
	for attempt := 0; ; attempt++ {
		op, err = c.api.Runtimes.Create(body).RuntimeId(id).RequestId(requestID).Context(ctx).Do()
		if err == nil {
			break
		}
		if attempt >= 2 || !retryable(err) {
			return "", fmt.Errorf("request %s: %w", name, err)
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("request %s: %w", name, ctx.Err())
		case <-time.After(c.pollInterval):
		}
	}
	return c.wait(ctx, name, op)
}

func (c *Client) wait(ctx context.Context, name string, op *api.Operation) (string, error) {
	if op.Error != nil {
		return "", operationError(op.Error.Code, op.Error.Message, op.Error.Details)
	}
	for !op.Done {
		if !strings.HasPrefix(op.Name, "operations/") {
			return name, fmt.Errorf("missing operation name for %s", name)
		}
		select {
		case <-ctx.Done():
			return name, fmt.Errorf("wait for %s (%s): %w", name, op.Name, ctx.Err())
		case <-time.After(c.pollInterval):
		}
		status, err := c.ops.Operations.Get(op.Name).Context(ctx).Do()
		if err != nil {
			if retryable(err) {
				continue
			}
			return name, fmt.Errorf("poll %s for %s: %w", op.Name, name, err)
		}
		if status.Error != nil {
			return "", operationError(status.Error.Code, status.Error.Message, status.Error.Details)
		}
		op.Done, op.Response = status.Done, status.Response
	}
	var runtime api.Runtime
	if err := json.Unmarshal(op.Response, &runtime); err != nil || runtime.Name != name {
		return "", fmt.Errorf("unexpected operation response for %s, refusing to use an unverified runtime", name)
	}
	return name, nil
}

func operationError(code int64, message string, details []googleapi.RawMessage) error {
	for _, detail := range details {
		var info api.ErrorInfo
		if json.Unmarshal(detail, &info) == nil && info.Reason != "" {
			return fmt.Errorf("Colab refused creation (code %d, %s): %s", code, info.Reason, message)
		}
	}
	return fmt.Errorf("Colab creation failed (code %d): %s", code, message)
}

func retryable(err error) bool {
	var e *googleapi.Error
	return errors.As(err, &e) && (e.Code == http.StatusTooManyRequests || e.Code >= 500)
}

// Get returns nil, nil for a runtime that has expired.
func (c *Client) Get(ctx context.Context, name string) (*api.Runtime, error) {
	r, err := c.api.Runtimes.Get(name).Context(ctx).Do()
	if missing(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if r.Name != name || r.RuntimeSpec == nil {
		return nil, fmt.Errorf("incomplete or unexpected Colab response for %s", name)
	}
	return r, nil
}

func missing(err error) bool {
	var e *googleapi.Error
	return errors.As(err, &e) && e.Code == http.StatusNotFound
}

func (c *Client) Delete(ctx context.Context, name string) error {
	_, err := c.api.Runtimes.Delete(name).AllowMissing(true).Context(ctx).Do()
	if missing(err) {
		return nil
	}
	return err
}
