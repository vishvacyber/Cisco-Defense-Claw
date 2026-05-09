// Copyright 2026 Cisco Systems, Inc. and its affiliates
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/defenseclaw/defenseclaw/internal/c3/tokenomics"
	"github.com/defenseclaw/defenseclaw/internal/config"
	"github.com/defenseclaw/defenseclaw/internal/telemetry"
)

const defaultC3TokenomicsWindow = 8 * 24 * time.Hour

func (a *APIServer) handleC3TokenomicsSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	q, err := parseTokenomicsQuery(r)
	if err != nil {
		a.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	realm := firstNonEmpty(
		r.URL.Query().Get("realm"),
		os.Getenv("DEFENSECLAW_SPLUNK_REALM"),
		os.Getenv("SPLUNK_REALM"),
		os.Getenv("O11Y_REALM"),
		os.Getenv("DEFENSECLAW_O11Y_REALM"),
		inferSplunkRealm(a.scannerCfg),
		"us1",
	)

	book, err := tokenomics.LoadPriceBook(os.Getenv("DEFENSECLAW_TOKENOMICS_PRICING_FILE"))
	if err != nil {
		a.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	queryer := a.tokenomicsQueryer
	if queryer == nil {
		if !c3TokenomicsGatewayTokenConfigured(a.scannerCfg) {
			a.writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": "gateway token is required for the C3 tokenomics endpoint",
				"hint":  "set gateway.token or OPENCLAW_GATEWAY_TOKEN before enabling Splunk-backed queries",
			})
			return
		}
		token := resolveSplunkAccessToken(a.scannerCfg)
		if token == "" {
			a.writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": "Splunk access token is not configured",
				"hint":  "verify existing otel.headers.X-SF-Token and SPLUNK_ACCESS_TOKEN configuration",
			})
			return
		}
		queryer = tokenomics.NewSignalFlowClient(
			realm,
			token,
			os.Getenv("DEFENSECLAW_SIGNALFLOW_ENDPOINT"),
		)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	rows, err := queryer.QueryTokens(ctx, q)
	if err != nil {
		a.writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	a.writeJSON(w, http.StatusOK, tokenomics.BuildResponse(rows, book, q, realm))
}

func c3TokenomicsGatewayTokenConfigured(cfg *config.Config) bool {
	return cfg != nil && strings.TrimSpace(cfg.Gateway.Token) != ""
}

func parseTokenomicsQuery(r *http.Request) (tokenomics.Query, error) {
	values := r.URL.Query()
	end := time.Now().UTC()
	if raw := values.Get("end"); raw != "" {
		parsed, err := parseFlexibleTime(raw)
		if err != nil {
			return tokenomics.Query{}, fmt.Errorf("end must be RFC3339 or Unix milliseconds")
		}
		end = parsed
	}

	start := end.Add(-defaultC3TokenomicsWindow)
	if raw := values.Get("window"); raw != "" {
		window, err := parseWindow(raw)
		if err != nil {
			return tokenomics.Query{}, err
		}
		start = end.Add(-window)
	}
	if raw := values.Get("start"); raw != "" {
		parsed, err := parseFlexibleTime(raw)
		if err != nil {
			return tokenomics.Query{}, fmt.Errorf("start must be RFC3339 or Unix milliseconds")
		}
		start = parsed
	}
	if !start.Before(end) {
		return tokenomics.Query{}, fmt.Errorf("start must be before end")
	}

	resolution := defaultTokenomicsResolution(end.Sub(start))
	if raw := values.Get("resolution"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			return tokenomics.Query{}, fmt.Errorf("resolution must be a positive Go duration such as 1m or 5m")
		}
		resolution = parsed
	}

	return tokenomics.Query{
		Start:       start.UTC(),
		End:         end.UTC(),
		Resolution:  resolution,
		Environment: strings.TrimSpace(values.Get("environment")),
		Agent:       strings.TrimSpace(values.Get("agent")),
		Service:     strings.TrimSpace(values.Get("service")),
	}, nil
}

func defaultTokenomicsResolution(window time.Duration) time.Duration {
	switch {
	case window > 24*time.Hour:
		return time.Hour
	case window > 6*time.Hour:
		return 5 * time.Minute
	default:
		return time.Minute
	}
}

func parseFlexibleTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, fmt.Errorf("empty time")
	}
	if ms, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.UnixMilli(ms).UTC(), nil
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func parseWindow(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(strings.TrimPrefix(raw, "-"))
	if raw == "" {
		return 0, fmt.Errorf("window must not be empty")
	}
	if strings.HasSuffix(raw, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(raw, "d"))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("window days must be positive")
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	window, err := time.ParseDuration(raw)
	if err != nil || window <= 0 {
		return 0, fmt.Errorf("window must be a positive duration such as 8d, 24h, or 30m")
	}
	return window, nil
}

func resolveSplunkAccessToken(cfg *config.Config) string {
	headers := map[string]string(nil)
	if cfg != nil {
		headers = cfg.OTel.Headers
	}
	return telemetry.ResolveSplunkAccessToken(headers)
}

func inferSplunkRealmFromEndpoints(endpoints ...string) string {
	re := regexp.MustCompile(`(?:ingest|api|stream)\.([a-z0-9-]+)\.(?:signalfx|observability\.splunkcloud)\.com`)
	for _, endpoint := range endpoints {
		match := re.FindStringSubmatch(endpoint)
		if len(match) == 2 {
			return match[1]
		}
	}
	return ""
}

func inferSplunkRealm(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	return inferSplunkRealmFromEndpoints(
		cfg.OTel.Endpoint,
		cfg.OTel.Traces.Endpoint,
		cfg.OTel.Metrics.Endpoint,
		cfg.OTel.Logs.Endpoint,
	)
}
