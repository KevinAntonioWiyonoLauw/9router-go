package dashboard

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

func fetchQoderUsage(ctx context.Context, accessToken string) usageResult {
	return fetchQoderUsageAt(ctx, accessToken, "https://openapi.qoder.sh/api/v2/quota/usage")
}

// fetchQoderUsageAt hits the provider's own openapi host, so Qoder and
// Qoder CN each read their own quota instead of sharing one endpoint.
func fetchQoderUsageAt(ctx context.Context, accessToken, usageURL string) usageResult {
	if strings.TrimSpace(accessToken) == "" {
		return usageResult{message: "Qoder usage unavailable: no access token", bare: true}
	}
	status, _, out, err := usageGet(ctx, usageURL, map[string]string{
		"Authorization": "Bearer " + strings.TrimSpace(accessToken),
		"Accept":        "application/json",
	})
	if err != nil {
		return usageResult{message: fmt.Sprintf("Qoder connected. Unable to fetch usage: %v", err), bare: true}
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		// The token is dead, not rate-limited. Qoder device tokens cannot be
		// refreshed — center.qoder.sh answers 403 for device tokens, which
		// upstream's own shared/qoder/constants.js documents — so re-authorizing
		// is the only way back. Say that instead of leaving a bare status code.
		return usageResult{
			plan:    "Qoder",
			message: "Qoder authentication expired. Please re-authorize this connection.",
			bare:    true,
		}
	}
	if status < 200 || status >= 300 {
		return usageResult{message: fmt.Sprintf("Qoder connected. Usage fetch returned %d.", status), bare: true}
	}
	body := usageJSON(out)
	if body == nil {
		return usageResult{message: "Qoder connected. Usage response was not JSON.", bare: true}
	}
	var expiresMs float64
	if e := usageNum(body["expiresAt"], 0); e > 0 {
		expiresMs = e
	}
	resetAt := ""
	if expiresMs > 0 {
		resetAt = time.UnixMilli(int64(expiresMs)).UTC().Format(time.RFC3339)
	}
	userQuota, _ := body["userQuota"].(map[string]any)
	orgQuota, _ := body["orgResourcePackage"].(map[string]any)
	addOnQuota, _ := body["addOnQuota"].(map[string]any)
	strOr := func(m map[string]any, k, fallback string) string {
		if s, _ := m[k].(string); s != "" {
			return s
		}
		return fallback
	}
	quotas := map[string]any{
		"user": map[string]any{
			"total": usageNum(userQuota["total"], 0), "used": usageNum(userQuota["used"], 0),
			"remaining": usageNum(userQuota["remaining"], 0), "unit": strOr(userQuota, "unit", "credits"),
			"resetAt": resetAt,
		},
		"organization": map[string]any{
			"total": usageNum(orgQuota["total"], 0), "used": usageNum(orgQuota["used"], 0),
			"remaining": usageNum(orgQuota["remaining"], 0), "unit": strOr(orgQuota, "unit", "credits"),
			"resetAt": resetAt,
		},
	}
	if addOnTotal := usageNum(addOnQuota["total"], 0); addOnTotal > 0 {
		addOnEntry := map[string]any{
			"total":        addOnTotal,
			"used":         usageNum(addOnQuota["used"], 0),
			"remaining":    usageNum(addOnQuota["remaining"], 0),
			"unit":         strOr(addOnQuota, "unit", "credits"),
			"resetAt":      "",
			"neverExpires": false,
		}
		if detailURL, ok := addOnQuota["detailUrl"].(string); ok && detailURL != "" {
			addOnEntry["detailUrl"] = detailURL
		}
		quotas["addOn"] = addOnEntry
	}
	extra := map[string]any{
		"totalUsagePercentage": usageNum(body["totalUsagePercentage"], 0),
	}
	if b, ok := body["isQuotaExceeded"].(bool); ok {
		extra["isQuotaExceeded"] = b
	}
	if expiresMs > 0 {
		extra["expiresAt"] = expiresMs
	}
	return usageResult{quotas: quotas, extra: extra}
}

// ---------- codebuddy-intl: POST billing meter ----------

var codebuddyIntlHeaders = map[string]string{
	"User-Agent":          "IDE/2.108.1 CodeBuddy/2.108.1",
	"X-Product":           "SaaS",
	"X-IDE-Type":          "IDE",
	"X-IDE-Name":          "IDE",
	"X-Requested-With":    "XMLHttpRequest",
	"X-Codebuddy-Request": "1",
	"Content-Type":        "application/json",
	"Accept":              "application/json",
}

func codebuddyNum(precise, plain any) float64 {
	if s, ok := precise.(string); ok && strings.TrimSpace(s) != "" {
		if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
	}
	return usageNum(plain, 0)
}

func codebuddyCycleEndMs(acc map[string]any) float64 {
	if s := usageResetTime(acc["CycleEndTime"]); s != "" {
		if tm, err := time.Parse(time.RFC3339, s); err == nil {
			return float64(tm.UnixMilli())
		}
	}
	return math.Inf(1)
}

func codebuddyIsRefill(acc map[string]any) bool {
	ce := codebuddyCycleEndMs(acc)
	// DeductionEndTime arrives in unix MILLISECONDS (e.g. 1790429257000);
	// upstream compares it directly against the cycle-end ms.
	de, ok := usageFiniteNum(acc["DeductionEndTime"])
	if math.IsInf(ce, 1) || !ok {
		return false
	}
	return de-ce > float64(2*24*60*60*1000)
}

func codebuddyCadence(acc map[string]any) string {
	start, end := usageResetTime(acc["CycleStartTime"]), usageResetTime(acc["CycleEndTime"])
	if start != "" && end != "" {
		if ts, err1 := time.Parse(time.RFC3339, start); err1 == nil {
			if te, err2 := time.Parse(time.RFC3339, end); err2 == nil {
				days := te.Sub(ts).Hours() / 24
				if days <= 1.5 {
					return "Daily"
				}
				if days <= 10 {
					return "Weekly"
				}
			}
		}
	}
	return "Monthly"
}

func fetchCodeBuddyIntlUsage(ctx context.Context, accessToken, apiKey string) usageResult {
	token := firstNonEmptyStr(accessToken, apiKey)
	if token == "" {
		return usageResult{message: "CodeBuddy (codebuddy-intl) credential not available."}
	}
	headers := map[string]string{"Authorization": "Bearer " + token}
	for k, v := range codebuddyIntlHeaders {
		headers[k] = v
	}
	status, _, out, err := usageDo(ctx, http.MethodPost, "https://www.codebuddy.ai/v2/billing/meter/get-user-resource", headers, []byte("{}"))
	if err != nil {
		return usageResult{message: fmt.Sprintf("CodeBuddy (codebuddy-intl) error: %v", err)}
	}
	if status == 401 || status == 403 {
		return usageResult{message: "CodeBuddy CN credential invalid or expired."}
	}
	if status < 200 || status >= 300 {
		return usageResult{message: fmt.Sprintf("CodeBuddy CN quota API error (%d).", status)}
	}
	body := usageJSON(out)
	if body == nil {
		return usageResult{message: "CodeBuddy (codebuddy-intl) error: invalid JSON"}
	}
	if code := usageNum(body["code"], -1); code != 0 {
		msg, _ := body["msg"].(string)
		if msg == "" {
			msg = "unknown"
		}
		return usageResult{message: fmt.Sprintf("CodeBuddy CN quota error: %s", msg)}
	}
	var data map[string]any
	if d, ok := body["data"].(map[string]any); ok {
		if r, ok := d["Response"].(map[string]any); ok {
			data, _ = r["Data"].(map[string]any)
		}
	}
	var accounts []any
	if a, ok := data["Accounts"].([]any); ok {
		accounts = a
	}
	if len(accounts) == 0 {
		return usageResult{message: "CodeBuddy CN connected. No credit package found."}
	}
	var refills, bonuses []map[string]any
	for _, a := range accounts {
		if acc, ok := a.(map[string]any); ok {
			if codebuddyIsRefill(acc) {
				refills = append(refills, acc)
			} else {
				bonuses = append(bonuses, acc)
			}
		}
	}
	sort.SliceStable(refills, func(i, j int) bool { return codebuddyCycleEndMs(refills[i]) < codebuddyCycleEndMs(refills[j]) })
	sort.SliceStable(bonuses, func(i, j int) bool { return codebuddyCycleEndMs(bonuses[i]) < codebuddyCycleEndMs(bonuses[j]) })
	quotas := map[string]any{}
	seen := map[string]int{}
	for _, acc := range refills {
		base := codebuddyCadence(acc)
		seen[base]++
		name := base
		if seen[base] > 1 {
			name = fmt.Sprintf("%s %d", base, seen[base])
		}
		quotas[name] = map[string]any{
			"used":      codebuddyNum(acc["CycleCapacityUsedPrecise"], acc["CycleCapacityUsed"]),
			"total":     codebuddyNum(acc["CycleCapacitySizePrecise"], acc["CycleCapacitySize"]),
			"resetAt":   usageResetTimeToNil(acc["CycleEndTime"]),
			"unlimited": false, "recurring": true,
		}
	}
	for i, acc := range bonuses {
		quotas[fmt.Sprintf("Bonus Pack %d", i+1)] = map[string]any{
			"used":      codebuddyNum(acc["CapacityUsedPrecise"], acc["CapacityUsed"]),
			"total":     codebuddyNum(acc["CapacitySizePrecise"], acc["CapacitySize"]),
			"resetAt":   usageResetTimeToNil(acc["CycleEndTime"]),
			"unlimited": false, "recurring": false,
		}
	}
	plan := "CodeBuddy"
	base := map[string]any{}
	if len(refills) > 0 {
		base = refills[0]
	} else if len(accounts) > 0 {
		if m, ok := accounts[0].(map[string]any); ok {
			base = m
		}
	}
	if p, _ := base["PackageName"].(string); p != "" {
		plan = p
	} else if p, _ := base["SubProductName"].(string); p != "" {
		plan = p
	}
	return usageResult{plan: plan, quotas: quotas}
}

// ---------- kiro: codewhisperer getUsageLimits (3 attempts) ----------
