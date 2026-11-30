package dashboard

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const (
	kiroCwHost            = "https://codewhisperer.us-east-1.amazonaws.com"
	kiroQHost             = "https://q.us-east-1.amazonaws.com"
	kiroLimitsPath        = "/getUsageLimits"
	kiroProfileARNBuilder = "arn:aws:codewhisperer:us-east-1:638616132270:profile/AAAACCCCXXXX"
	kiroProfileARNSocial  = "arn:aws:codewhisperer:us-east-1:699475941385:profile/EHGA3GRVQMUK"
)

func resolveKiroDefaultProfileARN(authMethod string) string {
	if authMethod == "google" || authMethod == "github" {
		return kiroProfileARNSocial
	}
	return kiroProfileARNBuilder
}

func parseKiroQuotaData(data map[string]any) usageResult {
	var list []any
	if l, ok := data["usageBreakdownList"].([]any); ok {
		list = l
	}
	resetAt := usageResetTime(firstNonEmptyAny(data["nextDateReset"], data["resetDate"]))
	quotas := map[string]any{}
	for _, item := range list {
		b, ok := item.(map[string]any)
		if !ok {
			continue
		}
		rt, _ := b["resourceType"].(string)
		rt = strings.ToLower(strings.TrimSpace(rt))
		if rt == "" {
			rt = "unknown"
		}
		// A pooling seat answers two CREDIT rows: the NON_POOLED one carries
		// usage but no limit, the POOLED one carries the shared pool. Keying
		// both by resourceType made the later row overwrite the earlier, so the
		// dashboard showed whichever came last — and when AWS sent the
		// limit-less row last it read as "0 total, -0.59 remaining". The
		// dimension is what tells them apart, so it always joins the key rather
		// than only on collision: which row lands first must not decide the
		// name a quota is shown under.
		if dim, _ := b["dimensionType"].(string); strings.TrimSpace(dim) != "" {
			rt += "_" + strings.ToLower(strings.TrimSpace(dim))
		}
		used := usageNum(b["currentUsageWithPrecision"], 0)
		limit, hasLimit := b["usageLimitWithPrecision"]
		unlimited := !hasLimit || limit == nil
		total, remaining := 0.0, 0.0
		if !unlimited {
			total = usageNum(limit, 0)
			remaining = total - used
		}
		quotas[rt] = map[string]any{
			"used": used, "total": total, "remaining": remaining,
			"resetAt":   usageResetTimeToNil(resetAtStr(resetAt)),
			"unlimited": unlimited,
		}
		if ft, ok := b["freeTrialInfo"].(map[string]any); ok {
			fu := usageNum(ft["currentUsageWithPrecision"], 0)
			ftot := usageNum(ft["usageLimitWithPrecision"], 0)
			fr := usageResetTime(ft["freeTrialExpiry"])
			if fr == "" {
				fr = resetAt
			}
			quotas[rt+"_freetrial"] = map[string]any{
				"used": fu, "total": ftot, "remaining": ftot - fu,
				"resetAt": usageResetTimeToNil(fr), "unlimited": false,
			}
		}
	}
	plan := "Kiro"
	if sub, ok := data["subscriptionInfo"].(map[string]any); ok {
		if title, _ := sub["subscriptionTitle"].(string); title != "" {
			plan = title
		}
	}
	return usageResult{plan: plan, quotas: quotas}
}

func resetAtStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func fetchKiroUsage(ctx context.Context, accessToken string, psd map[string]any) usageResult {
	// Without a credential every attempt sends an empty bearer and comes back as
	// an auth rejection, which reads as "your token expired" when the real
	// problem is that the connection was saved without one.
	if strings.TrimSpace(accessToken) == "" {
		return usageResult{message: "No Kiro credential is stored for this connection.", quotas: map[string]any{}}
	}
	authMethod, _ := psd["authMethod"].(string)
	if authMethod == "" {
		authMethod = "builder-id"
	}
	extra := map[string]string{}
	switch authMethod {
	case "api_key":
		extra["tokentype"] = "API_KEY"
	case "external_idp":
		extra["TokenType"] = "EXTERNAL_IDP"
	}
	var profileARN string
	if authMethod == "api_key" {
		profileARN, _ = psd["profileArn"].(string)
	} else {
		profileARN, _ = psd["profileArn"].(string)
		if profileARN == "" {
			profileARN = resolveKiroDefaultProfileARN(authMethod)
		}
	}
	params := url.Values{"isEmailRequired": {"true"}, "origin": {"AI_EDITOR"}, "resourceType": {"AGENTIC_REQUEST"}}
	type attempt struct {
		name    string
		method  string
		url     string
		headers map[string]string
		body    []byte
	}
	postBody := map[string]any{"origin": "AI_EDITOR", "resourceType": "AGENTIC_REQUEST"}
	if profileARN != "" {
		postBody["profileArn"] = profileARN
	}
	postBytes, _ := json.Marshal(postBody)
	qParams := url.Values{"origin": {"AI_EDITOR"}, "resourceType": {"AGENTIC_REQUEST"}}
	if profileARN != "" {
		qParams.Set("profileArn", profileARN)
	}
	base := map[string]string{
		"Authorization": "Bearer " + accessToken,
		"Accept":        "application/json",
	}
	cwGetHeaders := map[string]string{}
	for k, v := range base {
		cwGetHeaders[k] = v
	}
	cwGetHeaders["x-amz-user-agent"] = "aws-sdk-js/1.0.0 KiroIDE"
	cwGetHeaders["user-agent"] = "aws-sdk-js/1.0.0 KiroIDE"
	for k, v := range extra {
		cwGetHeaders[k] = v
	}
	cwPostHeaders := map[string]string{}
	for k, v := range base {
		cwPostHeaders[k] = v
	}
	cwPostHeaders["Content-Type"] = "application/x-amz-json-1.0"
	cwPostHeaders["x-amz-target"] = "AmazonCodeWhispererService.GetUsageLimits"
	for k, v := range extra {
		cwPostHeaders[k] = v
	}
	qGetHeaders := map[string]string{}
	for k, v := range base {
		qGetHeaders[k] = v
	}
	for k, v := range extra {
		qGetHeaders[k] = v
	}
	attempts := []attempt{
		{"codewhisperer-get", http.MethodGet, kiroCwHost + kiroLimitsPath + "?" + params.Encode(), cwGetHeaders, nil},
		{"codewhisperer-post", http.MethodPost, kiroCwHost, cwPostHeaders, postBytes},
		{"q-get", http.MethodGet, kiroQHost + kiroLimitsPath + "?" + qParams.Encode(), qGetHeaders, nil},
	}
	sawAuthError := false
	var lastErr string
	for _, a := range attempts {
		status, _, out, err := usageDo(ctx, a.method, a.url, a.headers, a.body)
		if err != nil {
			lastErr = a.name + ":" + err.Error()
			continue
		}
		if status < 200 || status >= 300 {
			t := strings.TrimSpace(string(out))
			if status == 401 || status == 403 {
				sawAuthError = true
			}
			lastErr = fmt.Sprintf("%s:%d", a.name, status)
			if t != "" {
				if len(t) > 120 {
					t = t[:120]
				}
				lastErr += ":" + t
			}
			continue
		}
		if data := usageJSON(out); data != nil {
			return parseKiroQuotaData(data)
		}
		lastErr = a.name + ":invalid JSON"
	}
	if sawAuthError && authMethod == "idc" {
		return usageResult{message: "Kiro quota API is unavailable for the current AWS IAM Identity Center session. Chat may still work. If this persists after renewing your session, reconnect Kiro.", quotas: map[string]any{}}
	}
	if sawAuthError && (authMethod == "google" || authMethod == "github") {
		return usageResult{message: "Kiro quota API authentication expired. Chat may still work.", quotas: map[string]any{}}
	}
	if sawAuthError {
		return usageResult{message: "Kiro quota API rejected the current token. Chat may still work.", quotas: map[string]any{}}
	}
	if lastErr != "" {
		return usageResult{message: fmt.Sprintf("Unable to fetch Kiro usage right now. (%s)", lastErr), quotas: map[string]any{}}
	}
	return usageResult{message: "Unable to fetch Kiro usage right now.", quotas: map[string]any{}}
}

// ---------- grok-cli: billing + user ----------
