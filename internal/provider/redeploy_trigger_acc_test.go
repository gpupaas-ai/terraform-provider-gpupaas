package provider_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/gpupaas-ai/gpupaas-go/mock/bmapi"
	"github.com/gpupaas-ai/gpupaas-go/mock/clusterapi"
	"github.com/gpupaas-ai/gpupaas-go/mock/vmapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// redeploy_trigger re-sends the whole desired spec on purpose (RC-57859): the platform keeps the requested spec after
// a failed day-2 operation, so the plan says "No changes" and nothing would ever be sent again. Setting or changing
// the value is an in-place update that sends the spec and waits; the same value does nothing; removing it does not
// redeploy.
func redeployTriggerSteps(addr string, cfg func(trigger string) string, posts func() int) []resource.TestStep {
	var before int
	remember := func(*terraform.State) error { before = posts(); return nil }
	sent := func(want int) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if n := posts() - before; n != want {
				return fmt.Errorf("%d spec POSTs since the last step, want %d", n, want)
			}
			return nil
		}
	}
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)}}
	empty := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
	return []resource.TestStep{
		{Config: cfg(""), Check: remember},
		{
			// Set for the first time: nothing else changed, and the spec is sent.
			Config: cfg("t1"), ConfigPlanChecks: update,
			Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(addr, "redeploy_trigger", "t1"), sent(1), remember),
		},
		{
			// The same value: no plan, nothing sent.
			Config: cfg("t1"), ConfigPlanChecks: empty,
			Check: resource.ComposeAggregateTestCheckFunc(sent(0), remember),
		},
		{
			Config: cfg("t2"), ConfigPlanChecks: update,
			Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(addr, "redeploy_trigger", "t2"), sent(1), remember),
		},
		{
			// Removed: an in-place change of the state only, nothing sent.
			Config: cfg(""), ConfigPlanChecks: update,
			Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckNoResourceAttr(addr, "redeploy_trigger"), sent(0)),
		},
	}
}

func trigger(v string) string {
	if v == "" {
		return ""
	}
	return fmt.Sprintf("  redeploy_trigger = %q", v)
}

func TestAccRedeployTrigger_virtualMachine(t *testing.T) {
	srv, _ := newVMMock(t, vmapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkVMGone(srv),
		Steps: redeployTriggerSteps(vmAddr,
			func(v string) string { return vmConfig(srv.URL, "", trigger(v)) },
			func() int { return countVM(srv, "POST ") }),
	})
}

func TestAccRedeployTrigger_bareMetal(t *testing.T) {
	srv, _ := newBMMock(t, bmapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		Steps: redeployTriggerSteps(bmAddr,
			func(v string) string { return bmConfig(srv.URL, "", trigger(v)) },
			func() int { return countBM(srv, "POST ") }),
	})
}

func TestAccRedeployTrigger_cluster(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkMKSGone(srv),
		Steps: redeployTriggerSteps(mksAddr,
			func(v string) string {
				return poolsConfigWith(srv.URL, "1.35", cpNetwork, "", tagsSpec(`env = "dev"`), trigger(v))
			},
			func() int { return countMKS(srv, "POST ") }),
	})
}

// A tags edit alone goes through the cheap metadata route; with a trigger the same edit sends the full spec.
func TestAccRedeployTrigger_clusterTagsEditWithTriggerSendsTheSpec(t *testing.T) {
	srv := newPoolsMock(t, clusterapi.Options{})
	var posts, patches int
	remember := func(*terraform.State) error {
		posts, patches = countMKS(srv, "POST "), countMKS(srv, "PATCH ")
		return nil
	}
	cfg := func(tag, trig string) string {
		return poolsConfigWith(srv.URL, "1.35", cpNetwork, "", tagsSpec(fmt.Sprintf("env = %q", tag)), trigger(trig))
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkMKSGone(srv),
		Steps: []resource.TestStep{
			{Config: cfg("dev", ""), Check: remember},
			{
				Config: cfg("prod", ""),
				Check: func(*terraform.State) error {
					if p, q := countMKS(srv, "POST ")-posts, countMKS(srv, "PATCH ")-patches; p != 0 || q != 1 {
						return fmt.Errorf("a tags edit sent %d POST and %d PATCH, want 0 and 1", p, q)
					}
					return remember(nil)
				},
			},
			{
				Config: cfg("dev", "t1"),
				Check: func(*terraform.State) error {
					if p, q := countMKS(srv, "POST ")-posts, countMKS(srv, "PATCH ")-patches; p != 1 || q != 0 {
						return fmt.Errorf("a tags edit with a trigger sent %d POST and %d PATCH, want 1 and 0", p, q)
					}
					return nil
				},
			},
		},
	})
}

// A redeploy that fails keeps the previous trigger in the state: the next plan shows the change again, and a plain
// apply retries it. (A trigger recorded as done would leave "No changes" and nothing to retry with.) The failure here
// is a refused POST, made by a proxy in front of the mock, which does not run a failing update itself.
func TestAccRedeployTrigger_aFailedRedeployIsRetriedByThePlainApply(t *testing.T) {
	var failing atomic.Bool
	srv, _ := newVMMock(t, vmapi.Options{})
	target, _ := url.Parse(srv.URL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing.Load() && r.Method == http.MethodPost {
			http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	cfg := vmConfig(front.URL, "", trigger("t1"))
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoFactories(),
		CheckDestroy:             checkVMGone(srv),
		Steps: []resource.TestStep{
			{Config: vmConfig(front.URL, "", "")},
			{
				PreConfig:   func() { failing.Store(true) },
				Config:      cfg,
				ExpectError: errRe(`Update VM failed`),
			},
			{
				// The failed run did not record the trigger: the plan still asks for it.
				PreConfig:          func() { failing.Store(false) },
				Config:             cfg,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: cfg,
				Check:  resource.TestCheckResourceAttr(vmAddr, "redeploy_trigger", "t1"),
			},
		},
	})
}
