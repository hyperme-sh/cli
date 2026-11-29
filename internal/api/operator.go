package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	DefaultOperatorIssuer = "https://auth.test.hyperme.sh/realms/controlplane"
	PathQuotaGrants       = "/api/v1/hypermesh/accounting/grants"
	operatorClientID      = "hypermesh-native"
	MaxOperatorSessionAge = 15 * time.Minute
)

var (
	uuidPattern     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	userCodePattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,32}$`)
)

func UUID(value string) (string, error) {
	if !uuidPattern.MatchString(value) {
		return "", errors.New("a UUID is required")
	}
	return strings.ToLower(value), nil
}

type GrantTarget struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type Quantity struct {
	Amount int64  `json:"amount"`
	Unit   string `json:"unit"`
}

type GrantRequest struct {
	Scope    GrantTarget `json:"scope"`
	Quantity Quantity    `json:"quantity"`
	Reason   string      `json:"reason"`
}

type Balance struct {
	Scope struct {
		TenantID  string `json:"tenant_id"`
		SubjectID string `json:"subject_id"`
	} `json:"scope"`
	Available Quantity `json:"available"`
	Reserved  Quantity `json:"reserved"`
	Consumed  Quantity `json:"consumed"`
}

type OperatorHTTPError struct {
	Status int
}

func (e *OperatorHTTPError) Error() string {
	return fmt.Sprintf("operator request failed (HTTP %d)", e.Status)
}

func (c *Client) GrantQuota(ctx context.Context, token, key string, grant GrantRequest) (Balance, error) {
	var result Balance
	if !validBearer(token) {
		return result, errors.New("operator session required. Run hypermesh login --operator")
	}
	target, err := operatorEndpoint(c.APIBase, PathQuotaGrants)
	if err != nil {
		return result, err
	}
	body, err := json.Marshal(grant)
	if err != nil {
		return result, err
	}
	response, err := c.operatorPost(ctx, target, "application/json", bytes.NewReader(body), map[string]string{
		"Authorization":   "Bearer " + token,
		HeaderTenantID:    c.TenantID,
		"Idempotency-Key": key,
	})
	if err != nil {
		return result, err
	}
	if response.status != http.StatusOK {
		return result, &OperatorHTTPError{Status: response.status}
	}
	if err := json.Unmarshal(response.body, &result); err != nil {
		return Balance{}, errors.New("Plane returned an invalid quota balance")
	}
	subject := grant.Scope.ID
	if grant.Scope.Kind == "organization" {
		subject = "org:" + subject
	}
	if result.Scope.TenantID != c.TenantID || result.Scope.SubjectID != subject {
		return Balance{}, errors.New("Plane returned a quota balance for a different scope")
	}
	for _, value := range []Quantity{result.Available, result.Reserved, result.Consumed} {
		if value.Unit != "milliseconds" || value.Amount < 0 {
			return Balance{}, errors.New("Plane returned an invalid quota balance")
		}
	}
	return result, nil
}

type deviceAuthorization struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

type operatorToken struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	Error       string `json:"error"`
}

// LoginOperator keeps the Keycloak token in memory and returns only Auth's short-lived tenant JWT.
func (c *Client) LoginOperator(ctx context.Context, issuer string, showCode func(string, string)) (string, time.Time, error) {
	var expires time.Time
	deviceURL, err := operatorEndpoint(issuer, "/protocol/openid-connect/auth/device")
	if err != nil {
		return "", expires, err
	}
	tokenURL, err := operatorEndpoint(issuer, "/protocol/openid-connect/token")
	if err != nil {
		return "", expires, err
	}
	switchURL, err := operatorEndpoint(c.APIBase, "/auth/switch-tenant")
	if err != nil {
		return "", expires, err
	}
	form := url.Values{"client_id": {operatorClientID}, "scope": {"openid"}}
	response, err := c.operatorPost(ctx, deviceURL, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()), nil)
	if err != nil {
		return "", expires, err
	}
	if response.status != http.StatusOK {
		return "", expires, fmt.Errorf("Keycloak could not start device login (HTTP %d)", response.status)
	}
	var device deviceAuthorization
	err = json.Unmarshal(response.body, &device)
	if err != nil || device.DeviceCode == "" || !userCodePattern.MatchString(device.UserCode) ||
		!sameHTTPSOrigin(issuer, device.VerificationURI) || device.ExpiresIn <= 0 ||
		device.ExpiresIn > int(time.Hour/time.Second) || device.Interval < 0 || device.Interval > device.ExpiresIn {
		return "", expires, errors.New("Keycloak returned an invalid device authorization")
	}
	showCode(device.VerificationURI, device.UserCode)
	pollCtx, cancel := context.WithTimeout(ctx, time.Duration(device.ExpiresIn)*time.Second)
	defer cancel()
	access, err := c.waitForOperator(pollCtx, tokenURL, device)
	if err != nil {
		return "", expires, err
	}
	body, err := json.Marshal(map[string]string{"tenant_id": c.TenantID})
	if err != nil {
		return "", expires, err
	}
	response, err = c.operatorPost(ctx, switchURL, "application/json", bytes.NewReader(body), map[string]string{
		"Authorization": "Bearer " + access,
	})
	if err != nil {
		return "", expires, err
	}
	if response.status != http.StatusOK {
		return "", expires, fmt.Errorf("Auth refused the tenant session (HTTP %d)", response.status)
	}
	var tenant operatorToken
	if json.Unmarshal(response.body, &tenant) != nil || !validBearer(tenant.AccessToken) ||
		!strings.EqualFold(tenant.TokenType, "Bearer") || tenant.ExpiresIn <= 0 ||
		tenant.ExpiresIn > int(MaxOperatorSessionAge/time.Second) {
		return "", expires, errors.New("Auth returned an invalid operator tenant session")
	}
	if !isOperatorTenant(tenant.AccessToken, c.TenantID) {
		return "", expires, errors.New("the signed-in tenant session does not have operator:resolve")
	}
	return tenant.AccessToken, time.Now().Add(time.Duration(tenant.ExpiresIn) * time.Second), nil
}

// Auth issued this token over verified TLS. These checks prevent storing a session
// for the wrong tenant or role. Plane verifies the signature on every grant.
func isOperatorTenant(token, tenantID string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var claims struct {
		TenantID    string   `json:"tenant_id"`
		BoundTenant string   `json:"https://spanopticon.dev/tenant_id"`
		Session     string   `json:"spanopticon_auth"`
		Subject     string   `json:"sub"`
		AccountType string   `json:"account_type"`
		Permissions []string `json:"permissions"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return false
	}
	bound := claims.BoundTenant
	if bound == "" {
		bound = claims.TenantID
	}
	if bound != tenantID || claims.Session != "tenant_session" || claims.Subject == "" || claims.AccountType == "service" {
		return false
	}
	for _, permission := range claims.Permissions {
		if permission == "operator:resolve" {
			return true
		}
	}
	return false
}

func (c *Client) waitForOperator(ctx context.Context, endpoint string, device deviceAuthorization) (string, error) {
	interval := 5 * time.Second
	if device.Interval > 0 {
		interval = time.Duration(device.Interval) * time.Second
	}
	form := url.Values{
		"client_id":   {operatorClientID},
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {device.DeviceCode},
	}
	for {
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", errors.New("operator device login expired or was canceled")
		case <-timer.C:
		}
		response, err := c.operatorPost(ctx, endpoint, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()), nil)
		if err != nil {
			return "", err
		}
		var token operatorToken
		if json.Unmarshal(response.body, &token) != nil {
			return "", errors.New("Keycloak returned an invalid operator login result")
		}
		if response.status == http.StatusOK && validBearer(token.AccessToken) && strings.EqualFold(token.TokenType, "Bearer") {
			return token.AccessToken, nil
		}
		if response.status != http.StatusBadRequest {
			return "", fmt.Errorf("Keycloak operator login failed (HTTP %d)", response.status)
		}
		switch token.Error {
		case "authorization_pending":
		case "slow_down":
			interval += 5 * time.Second
		case "expired_token":
			return "", errors.New("operator device login expired")
		case "access_denied":
			return "", errors.New("operator device login was denied")
		default:
			return "", errors.New("Keycloak rejected the operator device login")
		}
	}
}

func validBearer(value string) bool {
	return value != "" && strings.IndexFunc(value, func(r rune) bool {
		return r <= ' ' || r >= 127
	}) < 0
}

func operatorEndpoint(base, suffix string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("operator endpoints require an HTTPS URL without credentials, query, or fragment")
	}
	return JoinBase(u.String(), suffix)
}

func sameHTTPSOrigin(issuer, destination string) bool {
	from, err := url.Parse(issuer)
	if err != nil {
		return false
	}
	to, err := url.Parse(destination)
	return err == nil && to.Scheme == "https" && to.User == nil &&
		strings.EqualFold(from.Host, to.Host) && to.Fragment == "" &&
		strings.IndexFunc(destination, func(r rune) bool { return r <= ' ' || r >= 127 }) < 0
}

type operatorResponse struct {
	status int
	body   []byte
}

func (c *Client) operatorPost(ctx context.Context, target, contentType string, body io.Reader, headers map[string]string) (operatorResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, body)
	if err != nil {
		return operatorResponse{}, errors.New("could not construct operator request")
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	client := *c.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return operatorResponse{}, errors.New("could not reach the operator endpoint")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return operatorResponse{}, errors.New("could not read the operator endpoint response")
	}
	return operatorResponse{status: resp.StatusCode, body: data}, nil
}
