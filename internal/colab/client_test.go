package colab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	api "google.golang.org/api/colaboratory/v1beta"
	"google.golang.org/api/option"
)

const specsJSON = `{"runtimeSpecs":[
 {"key":{"variant":"VARIANT_GPU","accelerator":"T4","shape":"SHAPE_STANDARD"},"eligible":true},
 {"key":{"variant":"VARIANT_GPU","accelerator":"L4","shape":"SHAPE_STANDARD"},"eligible":false},
 {"key":{"variant":"VARIANT_CPU","accelerator":"NONE","shape":"SHAPE_HIGHMEM"},"eligible":true}
]}`

func mockClient(t *testing.T, handler http.Handler) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := newClient(t.Context(), option.WithEndpoint(server.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	client.pollInterval = time.Millisecond
	return client
}

func TestAccountAndEligibility(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1beta/subscription", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"tier":"SUBSCRIPTION_TIER_PRO"}`) })
	mux.HandleFunc("GET /v1beta/runtimespecs", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, specsJSON) })
	client := mockClient(t, mux)
	tier, specs, err := client.Account(t.Context())
	if err != nil || tier != "SUBSCRIPTION_TIER_PRO" || !slices.Equal(specs, []string{"CPU/NONE/HIGHMEM", "GPU/T4/STANDARD"}) {
		t.Fatalf("%v %v %v", tier, specs, err)
	}
	if _, err := client.Create(t.Context(), "GPU/L4/STANDARD", ""); err == nil || !strings.Contains(err.Error(), "Eligible specs") {
		t.Fatalf("expected ineligible spec error, got %v", err)
	}
}

func TestRuntimeLifecycle(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1beta/runtimespecs", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, specsJSON) })
	mux.HandleFunc("POST /v1beta/runtimes", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		rid, err := uuid.Parse(q.Get("requestId"))
		if err != nil || rid.Version() != 4 || !strings.HasPrefix(q.Get("runtimeId"), "tf-") {
			t.Error("wrong request or runtime ID")
		}
		var body api.Runtime
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.RuntimeSpec == nil || body.RuntimeSpec.Variant != "VARIANT_GPU" || body.RuntimeSpec.Shape != "SHAPE_STANDARD" || body.RuntimeSpec.Accelerator != "T4" || body.Version != "test-image" {
			t.Errorf("unexpected payload: %+v", body)
		}
		fmt.Fprintf(w, `{"name":"operations/%s"}`, q.Get("runtimeId"))
	})
	var polls int
	mux.HandleFunc("GET /v1/operations/{id}", func(w http.ResponseWriter, r *http.Request) {
		polls++
		switch polls {
		case 1:
			http.Error(w, "busy", 503)
		case 2:
			fmt.Fprint(w, `{"done":false}`)
		default:
			fmt.Fprintf(w, `{"done":true,"response":{"name":"runtimes/%s"}}`, r.PathValue("id"))
		}
	})
	mux.HandleFunc("GET /v1beta/runtimes/{id}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"name":"runtimes/%s","runtimeSpec":{"variant":"VARIANT_GPU","accelerator":"T4","shape":"SHAPE_STANDARD"}}`, r.PathValue("id"))
	})
	mux.HandleFunc("DELETE /v1beta/runtimes/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("allowMissing") != "true" {
			t.Error("delete must tolerate expired sessions")
		}
		fmt.Fprint(w, "{}")
	})
	c := mockClient(t, mux)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	name, err := c.Create(ctx, "GPU/T4/STANDARD", "test-image")
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := c.Get(ctx, name)
	if err != nil || runtime == nil || runtime.Name != name || Spec(runtime.RuntimeSpec) != "GPU/T4/STANDARD" {
		t.Fatalf("get %v: %v", runtime, err)
	}
	if err := c.Delete(ctx, name); err != nil {
		t.Fatal(err)
	}
}

func TestRefusedOrMismatchedOperation(t *testing.T) {
	for reason, response := range map[string]string{
		"NO_CAPACITY": `{"done":true,"error":{"code":9,"details":[{"reason":"NO_CAPACITY"}]}}`,
		"code 6":      `{"done":true,"error":{"code":6,"message":"already exists"}}`,
		"unverified":  `{"done":true,"response":{"name":"runtimes/other"}}`,
	} {
		t.Run(reason, func(t *testing.T) {
			c := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					fmt.Fprint(w, specsJSON)
					return
				}
				fmt.Fprint(w, response)
			}))
			name, err := c.Create(t.Context(), "GPU/T4/STANDARD", "")
			if name != "" || err == nil || !strings.Contains(err.Error(), reason) {
				t.Fatalf("name=%s, err=%v", name, err)
			}
		})
	}
}

func TestExpiryAndPermissionErrors(t *testing.T) {
	for _, status := range []int{404, 403} {
		c := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "unavailable", status) }))
		r, err := c.Get(t.Context(), "runtimes/test")
		if r != nil || (err == nil) != (status == 404) {
			t.Fatalf("GET status %d: %v", status, err)
		}
		if err := c.Delete(t.Context(), "runtimes/test"); (err == nil) != (status == 404) {
			t.Fatalf("DELETE status %d: %v", status, err)
		}
	}
}

func TestInterruptedPollKeepsID(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client := &Client{pollInterval: time.Hour}
	name, err := client.wait(ctx, "runtimes/test", &api.Operation{Name: "operations/test"})
	if name != "runtimes/test" || err == nil {
		t.Fatalf("lost assignment during interrupted create: %q, %v", name, err)
	}
}

func TestCreateRetryReusesIDs(t *testing.T) {
	var requestID, runtimeID string
	client := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			fmt.Fprint(w, specsJSON)
			return
		}
		q := r.URL.Query()
		if requestID == "" {
			requestID, runtimeID = q.Get("requestId"), q.Get("runtimeId")
			http.Error(w, "unavailable", 503)
			return
		}
		if requestID != q.Get("requestId") || runtimeID != q.Get("runtimeId") {
			t.Error("create retry changed IDs")
		}
		fmt.Fprintf(w, `{"done":true,"response":{"name":"runtimes/%s"}}`, runtimeID)
	}))
	name, err := client.Create(t.Context(), "GPU/T4/STANDARD", "")
	if err != nil || name == "" {
		t.Fatalf("retry failed: %v", err)
	}
}
