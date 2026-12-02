package provider_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/mock/bmapi"
	"github.com/gpupaas-ai/gpupaas-go/mock/vmapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// RC-58017: a day-2 change that fails or is cancelled leaves the platform holding the requested spec, so the state equals
// the configuration and the plan used to show nothing but the status outputs. Now the plan of a failed machine is an
// in-place update, and the plain apply sends the configuration again.
func failedDay2Steps(addr string, failing, heal *atomic.Bool, cfg func(publicIP string) string, posts func() int, failedMsg string) []resource.TestStep {
	var before int
	return []resource.TestStep{
		{Config: cfg("false")},
		{
			PreConfig:   func() { failing.Store(true) },
			Config:      cfg("true"),
			ExpectError: errRe(failedMsg),
		},
		{
			// The platform holds the new spec and the machine is failed: the plan must not be empty.
			Config:             cfg("true"),
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		},
		{
			// The apply sends the spec again; this run succeeds.
			PreConfig: func() { heal.Store(true); before = posts() },
			Config:    cfg("true"),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "status.phase", "running"),
				func(*terraform.State) error {
					if n := posts() - before; n != 1 {
						return fmt.Errorf("the retry sent %d spec POSTs, want 1", n)
					}
					return nil
				},
			),
		},
		{
			Config:           cfg("true"),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
		},
	}
}

// failedFront puts a proxy in front of a mock. While cancelled is set, every single-object answer reads status "failed":
// the run was cancelled, and the platform keeps the spec it was asked for (the mock stores it, as the real one does).
func failedFront(t *testing.T, target string, cancelled, heal *atomic.Bool) *httptest.Server {
	t.Helper()
	u, _ := url.Parse(target)
	proxy := httputil.NewSingleHostReverseProxy(u)
	proxy.ModifyResponse = func(r *http.Response) error {
		if heal.Load() && r.Request.Method == http.MethodPost {
			cancelled.Store(false) // the next run is not cancelled
		}
		if !cancelled.Load() || r.StatusCode != http.StatusOK {
			return nil
		}
		body, err := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil {
			return err
		}
		var obj map[string]any
		if json.Unmarshal(body, &obj) == nil {
			if st, ok := obj["status"].(map[string]any); ok && obj["spec"] != nil {
				st["status"], st["reason"], st["action"] = "failed", "The event was cancelled", "deploy"
				body, _ = json.Marshal(obj)
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		r.Header.Set("Content-Length", strconv.Itoa(len(body)))
		return nil
	}
	front := httptest.NewServer(proxy)
	t.Cleanup(front.Close)
	return front
}

func TestAccFailedDay2_bareMetalPlanRetriesTheChange(t *testing.T) {
	var cancelled, heal atomic.Bool
	srv, _ := newBMMock(t, bmapi.Options{})
	front := failedFront(t, srv.URL, &cancelled, &heal)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkBMGone(srv),
		Steps: failedDay2Steps(bmAddr, &cancelled, &heal,
			func(ip string) string { return bmConfig(front.URL, "    assign_public_ip = "+ip, "") },
			func() int { return countBM(srv, "POST ") }, "Bare metal update failed"),
	})
}

func TestAccFailedDay2_virtualMachinePlanRetriesTheChange(t *testing.T) {
	var cancelled, heal atomic.Bool
	srv, _ := newVMMock(t, vmapi.Options{})
	front := failedFront(t, srv.URL, &cancelled, &heal)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkVMGone(srv),
		Steps: failedDay2Steps(vmAddr, &cancelled, &heal,
			func(ip string) string { return vmConfig(front.URL, "    assign_public_ip = "+ip, "") },
			func() int { return countVM(srv, "POST ") }, "VM update failed"),
	})
}
