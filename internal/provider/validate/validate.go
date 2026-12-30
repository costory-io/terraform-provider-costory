// Package validate holds the plan-time checks shared by several resources.
package validate

import (
	"net/mail"
	"strings"
)

var costTypes = map[string]bool{
	"cost":                    true,
	"effective_cost":          true,
	"list_cost":               true,
	"contracted_cost":         true,
	"unblended_cost":          true,
	"net_unblended_cost":      true,
	"amortized_cost":          true,
	"net_amortized_cost":      true,
	"cost_without_promotions": true,
}

// IsCostType reports whether value is a Costory cost metric.
func IsCostType(value string) bool {
	return costTypes[value]
}

// IsEmail reports whether raw is a bare email address.
func IsEmail(raw string) bool {
	if strings.TrimSpace(raw) != raw {
		return false
	}
	parsed, err := mail.ParseAddress(raw)
	if err != nil || parsed.Name != "" || parsed.Address != raw {
		return false
	}
	at := strings.LastIndex(raw, "@")
	if at <= 0 || at >= len(raw)-1 {
		return false
	}
	domain := raw[at+1:]
	dot := strings.LastIndex(domain, ".")
	return dot > 0 && dot < len(domain)-1
}
