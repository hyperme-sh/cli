package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	operatorTestTenant = "11111111-1111-4111-8111-111111111111"
	operatorTestUser   = "22222222-2222-4222-8222-222222222222"
)

func TestGrantQuotaSendsOnlyOperatorSessionAndPreservesExactAmount(t *testing.T) {
	grant := GrantRequest{GrantTarget{"user", operatorTestUser}, Quantity{math.MaxInt64, "milliseconds"}, "Initial quota"}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != PathQuotaGrants ||
			r.Header.Get("Authorization") != "Bearer operator-token" ||
			r.Header.Get(HeaderTenantID) != operatorTestTenant ||
			r.Header.Get("Idempotency-Key") != "request-key" || r.Header.Get(HeaderAPIKey) != "" {
			t.Error("unexpected grant endpoint or credentials")
		}
		var got GrantRequest
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got != grant {
			t.Errorf("unexpected grant payload: %#v, %v", got, err)
		}
		var balance Balance
		balance.Scope.TenantID, balance.Scope.SubjectID = operatorTestTenant, operatorTestUser
		balance.Available = grant.Quantity
		balance.Reserved = Quantity{0, "milliseconds"}
		balance.Consumed = balance.Reserved
		if err := json.NewEncoder(w).Encode(balance); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	client := NewClient(server.URL, "", "org-api-key", operatorTestTenant)
	client.HTTP = server.Client()
	for range 2 {
		balance, err := client.GrantQuota(context.Background(), "operator-token", "request-key", grant)
		if err != nil || balance.Available.Amount != math.MaxInt64 {
			t.Fatalf("grant result lost precision: %#v, %v", balance, err)
		}
	}
}

func TestGrantQuotaDoesNotFollowRedirectOrReturnResponseBodies(t *testing.T) {
	var followed atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != PathQuotaGrants {
			followed.Store(true)
		}
		w.Header().Set("Location", "/redirect")
		w.WriteHeader(http.StatusTemporaryRedirect)
		fmt.Fprint(w, "operator-token")
	}))
	defer server.Close()
	client := NewClient(server.URL, "", "", operatorTestTenant)
	client.HTTP = server.Client()
	_, err := client.GrantQuota(context.Background(), "operator-token", "request-key", GrantRequest{})
	var status *OperatorHTTPError
	if !errors.As(err, &status) || status.Status != http.StatusTemporaryRedirect ||
		strings.Contains(err.Error(), "operator-token") || followed.Load() {
		t.Fatalf("redirect or error exposed a credential: %v", err)
	}
}

func TestOperatorDeviceLoginExchangesForTenantSession(t *testing.T) {
	claims := fmt.Sprintf(`{"tenant_id":%q,"spanopticon_auth":"tenant_session","sub":"operator","permissions":["operator:resolve"]}`, operatorTestTenant)
	tenantToken := "header." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".signature"
	var polls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/realms/controlplane/protocol/openid-connect/auth/device":
			if r.FormValue("client_id") != "hypermesh-native" || r.FormValue("scope") != "openid" {
				t.Error("incorrect public client or scope")
			}
			fmt.Fprintf(w, `{"device_code":"device-secret","user_code":"CODE-1","verification_uri":"https://%s/verify","expires_in":10,"interval":1}`, r.Host)
		case "/realms/controlplane/protocol/openid-connect/token":
			if r.FormValue("device_code") != "device-secret" || r.FormValue("client_id") != "hypermesh-native" ||
				r.FormValue("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" {
				t.Error("incorrect device-code exchange")
			}
			if polls.Add(1) == 1 {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"authorization_pending"}`)
				return
			}
			fmt.Fprint(w, `{"access_token":"keycloak-secret","token_type":"Bearer","refresh_token":"unused-secret"}`)
		case "/auth/switch-tenant":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["tenant_id"] != operatorTestTenant ||
				r.Header.Get("Authorization") != "Bearer keycloak-secret" || r.Header.Get(HeaderAPIKey) != "" {
				t.Error("incorrect tenant exchange")
			}
			fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":900}`, tenantToken)
		default:
			t.Errorf("unexpected login path: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	client := NewClient(server.URL, "", "org-key", operatorTestTenant)
	client.HTTP = server.Client()
	token, expiry, err := client.LoginOperator(context.Background(), server.URL+"/realms/controlplane", func(verificationURL, code string) {
		if verificationURL != server.URL+"/verify" || code != "CODE-1" {
			t.Error("wrong login prompt")
		}
	})
	if err != nil || token != tenantToken || time.Until(expiry) <= 0 || polls.Load() != 2 {
		t.Fatalf("operator device login failed: %v", err)
	}
	if isOperatorTenant(tenantToken, operatorTestUser) || isOperatorTenant("org-api-key", operatorTestTenant) {
		t.Fatal("accepted a foreign tenant or an API key as an operator session")
	}
}
