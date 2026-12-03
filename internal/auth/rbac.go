package auth

import (
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"

	"invoiceflow/internal/domain"
)

const (
	RoleFinance = "FINANCE"
	RoleSupport = "SUPPORT"
	RoleSRE     = "SRE"
	RoleAuditor = "AUDITOR"
	RoleAdmin   = "ADMIN"
	RoleSystem  = "SYSTEM"
)

type Capability string

const (
	CapIngestCorrect CapCapability = "ingest_correct"
	CapViewInvoice   CapCapability = "view_invoice"
	CapAuditVerify   CapCapability = "audit_verify"
	CapOpsReplay     CapCapability = "ops_replay"
	CapAdminConfig   CapCapability = "admin_config"
	CapRequestAI     CapCapability = "request_ai"
)

type CapCapability = Capability

// RoleMatrix encodes the exact RBAC table in Section 11.4.
var RoleMatrix = map[string]map[Capability]bool{
	RoleFinance: {
		CapIngestCorrect: true,
		CapViewInvoice:   true,
		CapAuditVerify:   true,
		CapRequestAI:     true,
	},
	RoleSupport: {
		CapViewInvoice: true,
	},
	RoleSRE: {
		CapViewInvoice: true, // PII fields redacted by MaskInvoiceForRole
		CapOpsReplay:   true,
		CapRequestAI:   true,
	},
	RoleAuditor: {
		CapViewInvoice: true,
		CapAuditVerify: true,
	},
	RoleAdmin: {
		CapViewInvoice: true,
		CapAuditVerify: true,
		CapOpsReplay:   true,
		CapAdminConfig: true,
		CapRequestAI:   true,
	},
	RoleSystem: {
		CapIngestCorrect: true,
	},
}

type Claims struct {
	Email     string   `json:"email"`
	Role      string   `json:"role"`
	EntityIDs []string `json:"entityIds"`
	jwt.RegisteredClaims
}

type contextKey struct{}

// IssueToken signs a short-lived JWT for local OIDC/demo personas and service accounts.
func IssueToken(secret, issuer, email, role string, entityIDs []string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = 8 * time.Hour
	}
	claims := Claims{
		Email:     email,
		Role:      strings.ToUpper(role),
		EntityIDs: entityIDs,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Subject:   email,
			IssuedAt:  jwt.NewNumericDate(time.Now().UTC()),
			ExpiresAt: jwt.NewNumericDate(time.Now().UTC().Add(ttl)),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return tok.SignedString([]byte(secret))
}

func ParseToken(secret, tokenStr string) (*Claims, error) {
	tok, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, echo.ErrUnauthorized
		}
		return []byte(secret), nil
	})
	if err != nil || !tok.Valid {
		return nil, echo.ErrUnauthorized
	}
	c, ok := tok.Claims.(*Claims)
	if !ok {
		return nil, echo.ErrUnauthorized
	}
	return c, nil
}

func HasCapability(role string, cap Capability) bool {
	caps, ok := RoleMatrix[strings.ToUpper(role)]
	return ok && caps[cap]
}

// JWTMiddleware validates bearer tokens (or query token for SSE EventSource) and injects Claims.
func JWTMiddleware(secret string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			authHdr := c.Request().Header.Get("Authorization")
			var raw string
			if strings.HasPrefix(authHdr, "Bearer ") {
				raw = strings.TrimPrefix(authHdr, "Bearer ")
			} else if q := c.QueryParam("token"); q != "" {
				raw = q
			}
			if raw == "" {
				return c.JSON(http.StatusUnauthorized, domain.UnauthorizedProblem("missing bearer token", c.Response().Header().Get("X-Trace-Id")))
			}
			claims, err := ParseToken(secret, raw)
			if err != nil {
				return c.JSON(http.StatusUnauthorized, domain.UnauthorizedProblem("invalid bearer token", c.Response().Header().Get("X-Trace-Id")))
			}
			c.Set("claims", claims)
			return next(c)
		}
	}
}

// RequireCapability enforces Section 11.4 least-privilege RBAC.
func RequireCapability(cap Capability) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			claims := GetClaims(c)
			if claims == nil || !HasCapability(claims.Role, cap) {
				return c.JSON(http.StatusForbidden, domain.ForbiddenProblem("insufficient role capability", c.Response().Header().Get("X-Trace-Id")))
			}
			return next(c)
		}
	}
}

func GetClaims(c echo.Context) *Claims {
	if v, ok := c.Get("claims").(*Claims); ok {
		return v
	}
	return nil
}

// MaskInvoiceForRole removes customer PII fields when viewed by SRE (Section 11.4 footnote).
func MaskInvoiceForRole(role string, inv domain.Invoice) domain.Invoice {
	if strings.ToUpper(role) != RoleSRE || inv.Canonical == nil {
		return inv
	}
	cp := *inv.Canonical
	cp.Customer.Name = "[REDACTED_PII]"
	cp.Customer.TIN = "[REDACTED_PII]"
	inv.Canonical = &cp
	return inv
}
