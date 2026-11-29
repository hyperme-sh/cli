package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperme-sh/hypermesh-cli/internal/api"
	"github.com/hyperme-sh/hypermesh-cli/internal/config"
)

const (
	grantTestTenant = "11111111-1111-4111-8111-111111111111"
	grantTestTarget = "22222222-2222-4222-8222-222222222222"
	grantTestToken  = "private-operator-session"
)

func TestGrantCommandConvertsHoursAndReplaysSameKey(t *testing.T) {
	var first atomic.Pointer[string]
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body api.GrantRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil ||
			body.Scope.Kind != "organization" || body.Scope.ID != grantTestTarget ||
			body.Quantity.Amount != 7200000 || body.Quantity.Unit != "milliseconds" || body.Reason != "Case 5" {
			t.Errorf("unexpected grant request: %#v", body)
		}
		if r.Header.Get("Authorization") != "Bearer "+grantTestToken || r.Header.Get(api.HeaderAPIKey) != "" {
			t.Error("wrong auth credential")
		}
		key := r.Header.Get("Idempotency-Key")
		if prior := first.Load(); prior == nil {
			first.Store(&key)
		} else if key != *prior {
			t.Error("retry changed idempotency key")
		}
		fmt.Fprintf(w, `{"scope":{"tenant_id":%q,"subject_id":%q},"available":{"amount":7200000,"unit":"milliseconds"},"reserved":{"amount":0,"unit":"milliseconds"},"consumed":{"amount":0,"unit":"milliseconds"}}`, grantTestTenant, "org:"+grantTestTarget)
	}))
	defer server.Close()
	r := grantTestRun(t, server)
	args := []string{"grant", "--organization-id", grantTestTarget, "--amount", "2", "--unit", "hours", "--reason", "Case 5"}
	out, diagnostic, err := executeGrant(r, args...)
	key := strings.TrimSpace(strings.TrimPrefix(diagnostic, "Idempotency-Key: "))
	if err != nil || len(key) != 32 || !strings.Contains(out, "7200000") {
		t.Fatalf("grant output missing amount or key: %s / %s / %v", out, diagnostic, err)
	}
	out, diagnostic, err = executeGrant(r, append(args, "--idempotency-key", key)...)
	if err != nil || !strings.Contains(diagnostic, key) || strings.Contains(out+diagnostic, grantTestToken) {
		t.Fatalf("retry failed or leaked session: %v", err)
	}
}

func TestGrantCommandMapsHTTPFailuresWithoutPrintingBody(t *testing.T) {
	for _, status := range []int{401, 403, 409, 422} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				fmt.Fprintln(w, grantTestToken)
			}))
			defer server.Close()
			out, diagnostic, err := executeGrant(grantTestRun(t, server), "grant", "--user-id", grantTestTarget,
				"--amount", "1", "--reason", "Case", "--idempotency-key", "keep-me")
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", status)) ||
				strings.Contains(out+diagnostic+err.Error(), grantTestToken) || !strings.Contains(diagnostic, "keep-me") {
				t.Fatal("did not preserve key and redact the server response")
			}
		})
	}
}

func TestGrantRefusesMissingHumanSessionAndOverflow(t *testing.T) {
	r := &run{cfg: config.Config{APIBase: "https://plane.invalid", TenantID: grantTestTenant, Dir: t.TempDir()}}
	r.client = api.NewClient(r.cfg.APIBase, "", "org-key", grantTestTenant)
	_, _, err := executeGrant(r, "grant", "--user-id", grantTestTarget, "--amount", "1", "--reason", "Case")
	if err == nil || !strings.Contains(err.Error(), "login --operator") {
		t.Fatalf("expected a human session error: %v", err)
	}
	if _, err := quotaGrantRequest(grantTestTarget, "", math.MaxInt64, "hours", "Case"); err == nil {
		t.Fatal("hours conversion overflow was accepted")
	}
	for _, name := range []string{"hypermesh", "hm"} {
		root := New(name)
		command, _, err := root.Find([]string{"accounting", "grant"})
		if err != nil || command.Name() != "grant" {
			t.Errorf("%s accounting grant unavailable: %v", name, err)
		}
		command, _, err = root.Find([]string{"login"})
		if err != nil || command.Flags().Lookup("operator") == nil {
			t.Errorf("%s login --operator unavailable: %v", name, err)
		}
	}
}

func grantTestRun(t *testing.T, server *httptest.Server) *run {
	t.Helper()
	cfg := config.Config{APIBase: server.URL, TenantID: grantTestTenant, Dir: t.TempDir()}
	if err := cfg.WriteOperatorSession(grantTestToken, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	client := api.NewClient(server.URL, "", "org-credential", grantTestTenant)
	client.HTTP = server.Client()
	return &run{cfg: cfg, client: client, json: true}
}

func executeGrant(r *run, args ...string) (string, string, error) {
	cmd := newAccountingCmd(r)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	var out, diagnostic bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&diagnostic)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), diagnostic.String(), err
}
