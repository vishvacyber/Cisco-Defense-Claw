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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/defenseclaw/defenseclaw/internal/c3/tokenomics"
	"github.com/defenseclaw/defenseclaw/internal/config"
)

type fakeTokenomicsQueryer struct {
	got  tokenomics.Query
	rows []tokenomics.TokenRow
	err  error
}

func (f *fakeTokenomicsQueryer) QueryTokens(_ context.Context, q tokenomics.Query) ([]tokenomics.TokenRow, error) {
	f.got = q
	return f.rows, f.err
}

func TestHandleC3TokenomicsSummary(t *testing.T) {
	fake := &fakeTokenomicsQueryer{
		rows: []tokenomics.TokenRow{
			{
				AgentName: "incident-agent", ServiceName: "defenseclaw", Environment: "prod",
				Provider: "openai", Model: "gpt-4o-mini", TokenType: "input", Tokens: 1000,
			},
			{
				AgentName: "incident-agent", ServiceName: "defenseclaw", Environment: "prod",
				Provider: "openai", Model: "gpt-4o-mini", TokenType: "output", Tokens: 200,
			},
		},
	}
	api := &APIServer{tokenomicsQueryer: fake}
	req := httptest.NewRequest(http.MethodGet,
		"/v1/c3/agent-tokenomics/summary?start=2026-05-01T00:00:00Z&end=2026-05-09T00:00:00Z&environment=prod&agent=incident-agent&service=defenseclaw",
		nil,
	)
	rec := httptest.NewRecorder()

	api.handleC3TokenomicsSummary(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if fake.got.Environment != "prod" || fake.got.Agent != "incident-agent" || fake.got.Service != "defenseclaw" {
		t.Fatalf("query = %#v", fake.got)
	}
	var resp tokenomics.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Summary.TotalTokens != 1200 {
		t.Fatalf("total tokens = %v", resp.Summary.TotalTokens)
	}
	if resp.TopAgents[0].Cost.Currency != "USD" {
		t.Fatalf("cost = %#v", resp.TopAgents[0].Cost)
	}
}

func TestHandleC3TokenomicsSummaryRequiresGatewayTokenForLiveQueryer(t *testing.T) {
	api := &APIServer{scannerCfg: &config.Config{}}
	req := httptest.NewRequest(http.MethodGet, "/v1/c3/agent-tokenomics/summary", nil)
	rec := httptest.NewRecorder()

	api.handleC3TokenomicsSummary(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() == "" {
		t.Fatal("expected error body")
	}
}

func TestHandleC3TokenomicsSummaryRequiresSplunkTokenForLiveQueryer(t *testing.T) {
	t.Setenv("SPLUNK_ACCESS_TOKEN", "")

	api := &APIServer{scannerCfg: &config.Config{Gateway: config.GatewayConfig{Token: "api-token"}}}
	req := httptest.NewRequest(http.MethodGet, "/v1/c3/agent-tokenomics/summary", nil)
	rec := httptest.NewRecorder()

	api.handleC3TokenomicsSummary(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() == "" {
		t.Fatal("expected error body")
	}
}

func TestResolveSplunkAccessTokenUsesOTelHeaderPath(t *testing.T) {
	t.Setenv("SPLUNK_ACCESS_TOKEN", "")
	t.Setenv("TOKENOMICS_TEST_TOKEN", "from-otel-header")

	cfg := &config.Config{
		OTel: config.OTelConfig{
			Headers: map[string]string{
				"X-SF-Token": "${TOKENOMICS_TEST_TOKEN}",
			},
		},
	}
	if got := resolveSplunkAccessToken(cfg); got != "from-otel-header" {
		t.Fatalf("resolveSplunkAccessToken() = %q", got)
	}
}

func TestResolveSplunkAccessTokenDoesNotAutoInjectSplunkAccessToken(t *testing.T) {
	t.Setenv("SPLUNK_ACCESS_TOKEN", "from-splunk-access-token")

	if got := resolveSplunkAccessToken(&config.Config{}); got != "" {
		t.Fatalf("resolveSplunkAccessToken() = %q", got)
	}
}

func TestC3TokenomicsEndpointUsesMuxTokenAuth(t *testing.T) {
	fake := &fakeTokenomicsQueryer{
		rows: []tokenomics.TokenRow{
			{
				AgentName: "incident-agent", ServiceName: "defenseclaw", Environment: "prod",
				Provider: "openai", Model: "gpt-4o-mini", TokenType: "input", Tokens: 1000,
			},
		},
	}
	api := &APIServer{
		scannerCfg:        &config.Config{Gateway: config.GatewayConfig{Token: "api-token"}},
		tokenomicsQueryer: fake,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/c3/agent-tokenomics/summary", api.handleC3TokenomicsSummary)
	handler := api.tokenAuth(mux)

	req := httptest.NewRequest(http.MethodGet, "/v1/c3/agent-tokenomics/summary", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/c3/agent-tokenomics/summary", nil)
	req.Header.Set("X-DefenseClaw-Token", "api-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestParseTokenomicsWindow(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet,
		"/v1/c3/agent-tokenomics/summary?end=2026-05-09T00:00:00Z&window=-8d&resolution=5m",
		nil,
	)
	q, err := parseTokenomicsQuery(req)
	if err != nil {
		t.Fatalf("parseTokenomicsQuery() error = %v", err)
	}
	if got := q.End.Sub(q.Start); got != 8*24*time.Hour {
		t.Fatalf("window = %s", got)
	}
	if q.Resolution != 5*time.Minute {
		t.Fatalf("resolution = %s", q.Resolution)
	}
}
