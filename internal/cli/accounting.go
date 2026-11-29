package cli

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hyperme-sh/hypermesh-cli/internal/api"
)

func newOperatorLoginCmd(r *run) *cobra.Command {
	var operator bool
	var issuer, tenant string
	cmd := &cobra.Command{
		Use: "login", Short: "Sign in as a human operator with a device code", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !operator {
				return errors.New("use hypermesh login --operator or hypermesh auth login for an org API key")
			}
			if err := r.selectOperatorTenant(tenant); err != nil {
				return err
			}
			if issuer == "" {
				issuer = strings.TrimSpace(os.Getenv("HYPERMESH_OPERATOR_ISSUER"))
			}
			if issuer == "" {
				issuer = api.DefaultOperatorIssuer
			}
			token, expires, err := r.client.LoginOperator(cmd.Context(), issuer, func(url, code string) {
				fmt.Fprintf(cmd.ErrOrStderr(), "Open %s and enter code %s\n", url, code)
			})
			if err != nil {
				return err
			}
			if err := r.cfg.WriteOperatorSession(token, expires); err != nil {
				return err
			}
			if r.json {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]string{
					"tenant_id": r.cfg.TenantID, "expires_at": expires.UTC().Format("2006-01-02T15:04:05Z"),
				})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Signed in as an operator for tenant %s\n", r.cfg.TenantID)
			return err
		},
	}
	cmd.Flags().BoolVar(&operator, "operator", false, "use Keycloak device-code login")
	cmd.Flags().StringVar(&tenant, "tenant-id", "", "tenant UUID (defaults to the configured tenant)")
	cmd.Flags().StringVar(&issuer, "issuer", "", "HTTPS Keycloak realm URL (defaults to HYPERMESH_OPERATOR_ISSUER or TEST)")
	return cmd
}

func newAccountingCmd(r *run) *cobra.Command {
	cmd := &cobra.Command{Use: "accounting", Short: "Manage internal quota"}
	cmd.AddCommand(newAccountingGrantCmd(r))
	return cmd
}

func newAccountingGrantCmd(r *run) *cobra.Command {
	var user, org, tenant, unit, reason, key string
	var amount int64
	cmd := &cobra.Command{
		Use: "grant", Short: "Grant internal quota to a user or organization", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			grant, err := quotaGrantRequest(user, org, amount, unit, reason)
			if err != nil {
				return err
			}
			if err := r.selectOperatorTenant(tenant); err != nil {
				return err
			}
			token, err := r.cfg.OperatorSession()
			if err != nil {
				return err
			}
			requestKey := key
			if !cmd.Flags().Changed("idempotency-key") {
				var random [16]byte
				if _, err := rand.Read(random[:]); err != nil {
					return errors.New("could not generate an idempotency key")
				}
				requestKey = hex.EncodeToString(random[:])
			}
			if strings.TrimSpace(requestKey) == "" || strings.IndexFunc(requestKey, func(r rune) bool {
				return r < ' ' || r > '~'
			}) >= 0 || requestKey == token {
				return errors.New("idempotency key must contain printable nonblank text")
			}
			// Write the key before sending so an uncertain result can be replayed.
			if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "Idempotency-Key: %s\n", requestKey); err != nil {
				return err
			}
			balance, err := r.client.GrantQuota(cmd.Context(), token, requestKey, grant)
			if err != nil {
				return describeGrantError(err)
			}
			if r.json {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(balance)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Scope: %s\nAvailable: %d ms\nReserved: %d ms\nConsumed: %d ms\n",
				balance.Scope.SubjectID, balance.Available.Amount, balance.Reserved.Amount, balance.Consumed.Amount)
			return err
		},
	}
	cmd.Flags().StringVar(&user, "user-id", "", "user UUID")
	cmd.Flags().StringVar(&org, "organization-id", "", "organization UUID")
	cmd.Flags().StringVar(&tenant, "tenant-id", "", "tenant UUID (defaults to the configured tenant)")
	cmd.Flags().Int64Var(&amount, "amount", 0, "integer quota amount")
	cmd.Flags().StringVar(&unit, "unit", "milliseconds", "milliseconds or hours")
	cmd.Flags().StringVar(&reason, "reason", "", "reason for the grant audit record")
	cmd.Flags().StringVar(&key, "idempotency-key", "", "key to reuse when repeating a request")
	cmd.MarkFlagsOneRequired("user-id", "organization-id")
	cmd.MarkFlagsMutuallyExclusive("user-id", "organization-id")
	_ = cmd.MarkFlagRequired("amount")
	_ = cmd.MarkFlagRequired("reason")
	return cmd
}

func quotaGrantRequest(user, org string, amount int64, unit, reason string) (api.GrantRequest, error) {
	if (user == "") == (org == "") {
		return api.GrantRequest{}, errors.New("provide one of --user-id or --organization-id")
	}
	kind, selected := "user", user
	if org != "" {
		kind, selected = "organization", org
	}
	id, err := api.UUID(selected)
	if err != nil {
		return api.GrantRequest{}, errors.New("grant target must be a UUID")
	}
	if strings.TrimSpace(reason) == "" || strings.ContainsRune(reason, 0) {
		return api.GrantRequest{}, errors.New("grant reason is required")
	}
	if amount < 0 {
		return api.GrantRequest{}, errors.New("grant amount must be nonnegative")
	}
	switch unit {
	case "hours":
		const millisecondsPerHour = 3600000
		if amount > math.MaxInt64/millisecondsPerHour {
			return api.GrantRequest{}, errors.New("grant amount in milliseconds exceeds the signed 64-bit limit")
		}
		amount *= millisecondsPerHour
	case "milliseconds":
	default:
		return api.GrantRequest{}, errors.New("grant unit must be milliseconds or hours")
	}
	return api.GrantRequest{
		Scope:    api.GrantTarget{Kind: kind, ID: id},
		Quantity: api.Quantity{Amount: amount, Unit: "milliseconds"},
		Reason:   reason,
	}, nil
}

func (r *run) selectOperatorTenant(tenant string) error {
	if tenant == "" {
		tenant = r.cfg.TenantID
	}
	id, err := api.UUID(tenant)
	if err != nil {
		return errors.New("a valid tenant UUID is required. Set --tenant-id or HYPERMESH_TENANT_ID")
	}
	r.cfg.TenantID = id
	r.client.TenantID = id
	return nil
}

func describeGrantError(err error) error {
	var status *api.OperatorHTTPError
	if !errors.As(err, &status) {
		return err
	}
	switch status.Status {
	case 401:
		return errors.New("operator session is missing or expired (HTTP 401). Run hypermesh login --operator")
	case 403:
		return errors.New("quota grant refused (HTTP 403). Check the tenant and operator:resolve permission")
	case 409:
		return errors.New("quota grant conflict (HTTP 409). Check the original request or whether Plane uses internal accounting")
	case 422:
		return errors.New("invalid quota grant (HTTP 422). Check the target, reason, and quantity")
	default:
		return status
	}
}
