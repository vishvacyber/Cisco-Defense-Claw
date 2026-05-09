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

package tokenomics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildResponseAggregatesTokensAndCost(t *testing.T) {
	q := Query{
		Start:      time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
		End:        time.Date(2026, 5, 9, 0, 0, 0, 0, time.UTC),
		Resolution: time.Minute,
	}
	rows := []TokenRow{
		{
			AgentName: "incident-agent", ServiceName: "defenseclaw", Environment: "prod",
			Provider: "openai", Model: "gpt-4o-mini", TokenType: "input", Tokens: 1_000_000,
		},
		{
			AgentName: "incident-agent", ServiceName: "defenseclaw", Environment: "prod",
			Provider: "openai", Model: "gpt-4o-mini", TokenType: "output", Tokens: 500_000,
		},
		{
			AgentName: "triage-agent", ServiceName: "defenseclaw", Environment: "prod",
			Provider: "openai", Model: "unknown-model", TokenType: "input", Tokens: 1000,
		},
	}

	resp := BuildResponse(rows, DefaultPriceBook(), q, "us1")
	if resp.SchemaVersion != SchemaVersion {
		t.Fatalf("schema version = %q", resp.SchemaVersion)
	}
	if resp.Summary.TotalTokens != 1_501_000 {
		t.Fatalf("total tokens = %v", resp.Summary.TotalTokens)
	}
	if resp.Summary.Cost.Input != 0.15 {
		t.Fatalf("input cost = %v, want 0.15", resp.Summary.Cost.Input)
	}
	if resp.Summary.Cost.Output != 0.30 {
		t.Fatalf("output cost = %v, want 0.30", resp.Summary.Cost.Output)
	}
	if resp.Summary.Cost.PricingStatus != "partial" {
		t.Fatalf("pricing status = %q, want partial", resp.Summary.Cost.PricingStatus)
	}
	if len(resp.Pricing.MissingModels) != 1 || resp.Pricing.MissingModels[0] != "openai/unknown-model" {
		t.Fatalf("missing models = %#v", resp.Pricing.MissingModels)
	}
	if len(resp.TopAgents) != 2 || resp.TopAgents[0].AgentName != "incident-agent" {
		t.Fatalf("top agents = %#v", resp.TopAgents)
	}
}

func TestBuildResponseKeepsAgentModelCostsScopedByServiceAndEnvironment(t *testing.T) {
	q := Query{
		Start:      time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
		End:        time.Date(2026, 5, 9, 0, 0, 0, 0, time.UTC),
		Resolution: time.Minute,
	}
	rows := []TokenRow{
		{
			AgentName: "incident-agent", ServiceName: "defenseclaw", Environment: "production",
			Provider: "openai", Model: "gpt-4o-mini", TokenType: "input", Tokens: 1_000_000,
		},
		{
			AgentName: "incident-agent", ServiceName: "defenseclaw", Environment: "staging",
			Provider: "openai", Model: "gpt-4o-mini", TokenType: "input", Tokens: 100_000,
		},
		{
			AgentName: "incident-agent", ServiceName: "other-service", Environment: "production",
			Provider: "openai", Model: "gpt-4o-mini", TokenType: "input", Tokens: 10_000,
		},
	}

	resp := BuildResponse(rows, DefaultPriceBook(), q, "us1")
	if len(resp.TopAgents) != 3 {
		t.Fatalf("top agents = %#v", resp.TopAgents)
	}
	for _, agent := range resp.TopAgents {
		if len(agent.Models) != 1 {
			t.Fatalf("agent %s/%s models = %#v", agent.ServiceName, agent.Environment, agent.Models)
		}
		if agent.Models[0].Tokens != agent.Tokens {
			t.Fatalf("agent %s/%s model tokens = %v, want %v", agent.ServiceName, agent.Environment, agent.Models[0].Tokens, agent.Tokens)
		}
		if agent.Models[0].Cost.Total != agent.Cost.Total {
			t.Fatalf("agent %s/%s model cost = %v, want %v", agent.ServiceName, agent.Environment, agent.Models[0].Cost.Total, agent.Cost.Total)
		}
	}
}

func TestParseSignalFlowSSE(t *testing.T) {
	stream := strings.NewReader(`event: metadata
data: {"tsId":"ts-1","properties":{"gen_ai.agent.name":"incident-agent","gen_ai.provider.name":"openai","gen_ai.request.model":"gpt-4o-mini","gen_ai.token.type":"input","service.name":"defenseclaw","deployment.environment":"prod"}}

event: data
data: {"data":[{"tsId":"ts-1","value":100},{"tsId":"ts-1","value":50}]}

`)
	events, err := parseSignalFlowSSE(stream)
	if err != nil {
		t.Fatalf("parseSignalFlowSSE() error = %v", err)
	}
	rows := tokenRowsFromEvents(events)
	if len(rows) != 1 {
		t.Fatalf("rows = %#v", rows)
	}
	row := rows[0]
	if row.AgentName != "incident-agent" || row.Tokens != 150 || row.TokenType != "input" {
		t.Fatalf("row = %#v", row)
	}
}

func TestParseSignalFlowSSEStopsAtTargetTimestamp(t *testing.T) {
	stream := strings.NewReader(`event: metadata
data: {"tsId":"ts-1","properties":{"gen_ai.agent.name":"incident-agent","gen_ai.provider.name":"openai","gen_ai.request.model":"gpt-4o-mini","gen_ai.token.type":"input","service.name":"defenseclaw","deployment.environment":"prod"}}

event: data
data: {"logicalTimestampMs":120000,"data":[{"tsId":"ts-1","value":100}]}

event: error
data: {"message":"this should not be read","code":"AFTER_TARGET"}

`)
	events, err := parseSignalFlowSSEUntil(stream, 120000)
	if err != nil {
		t.Fatalf("parseSignalFlowSSEUntil() error = %v", err)
	}
	rows := tokenRowsFromEvents(events)
	if len(rows) != 1 || rows[0].Tokens != 100 {
		t.Fatalf("rows = %#v", rows)
	}
}

func TestSignalFlowTargetTimestamp(t *testing.T) {
	end := time.UnixMilli(123456)
	got := signalFlowTargetTimestamp(end, time.Minute)
	if got != 120000 {
		t.Fatalf("target timestamp = %d, want 120000", got)
	}

	end = time.Date(2026, 5, 9, 12, 34, 56, 0, time.UTC)
	got = signalFlowTargetTimestamp(end, 5*time.Minute)
	want := time.Date(2026, 5, 9, 12, 30, 0, 0, time.UTC).UnixMilli()
	if got != want {
		t.Fatalf("target timestamp = %d, want %d", got, want)
	}
}

func TestDecodeDataMessageHandlesWrappedHeartbeat(t *testing.T) {
	msg, err := decodeDataMessage([]byte(`{"message":{"logicalTimestampMs":120000,"data":[]}}`))
	if err != nil {
		t.Fatalf("decodeDataMessage() error = %v", err)
	}
	if msg.LogicalTimestampMs != 120000 {
		t.Fatalf("logical timestamp = %d, want 120000", msg.LogicalTimestampMs)
	}
	if len(msg.Data) != 0 {
		t.Fatalf("data = %#v, want empty", msg.Data)
	}
}

func TestParseSignalFlowSSEReturnsStreamError(t *testing.T) {
	for _, streamBody := range []string{
		`event: error
data: {"message":"invalid SignalFlow program","code":"BAD_PROGRAM"}

`,
		`event: error-message
data: {"message":{"message":"invalid SignalFlow program","code":"BAD_PROGRAM"}}

`,
	} {
		stream := strings.NewReader(streamBody)
		_, err := parseSignalFlowSSE(stream)
		if err == nil {
			t.Fatal("expected stream error")
		}
		if !strings.Contains(err.Error(), "BAD_PROGRAM") {
			t.Fatalf("error = %v", err)
		}
	}
}

func TestPriceBookMatchesDatedModelAliases(t *testing.T) {
	book := DefaultPriceBook()
	cost := book.Estimate("anthropic", "claude-sonnet-4-5-20250929", 1_000_000, 1_000_000)
	if !cost.Estimated || cost.PricingStatus != "priced" {
		t.Fatalf("cost = %#v", cost)
	}
	if cost.Input != 3 || cost.Output != 15 {
		t.Fatalf("cost = %#v", cost)
	}
}

func TestDefaultPriceBookPricesModelOnlyFallback(t *testing.T) {
	book := DefaultPriceBook()
	cost := book.Estimate("defenseclaw", "gpt-4o-mini", 1_000_000, 1_000_000)
	if !cost.Estimated || cost.PricingStatus != "priced" {
		t.Fatalf("cost = %#v", cost)
	}
	if cost.Input != 0.15 || cost.Output != 0.60 {
		t.Fatalf("cost = %#v", cost)
	}
}

func TestDefaultPriceBookCoversDirectProviderModelAliases(t *testing.T) {
	book := DefaultPriceBook()
	tests := []struct {
		name     string
		provider string
		model    string
		input    float64
		output   float64
	}{
		{
			name:     "openai current",
			provider: "openai",
			model:    "gpt-5.2",
			input:    1.75,
			output:   14.00,
		},
		{
			name:     "azure current",
			provider: "azure",
			model:    "gpt-4.1-mini",
			input:    0.40,
			output:   1.60,
		},
		{
			name:     "openrouter openai namespace",
			provider: "openrouter",
			model:    "openai/gpt-4o-mini",
			input:    0.15,
			output:   0.60,
		},
		{
			name:     "anthropic dated alias",
			provider: "anthropic",
			model:    "claude-3-5-sonnet-20241022",
			input:    3.00,
			output:   15.00,
		},
		{
			name:     "bedrock regional anthropic alias",
			provider: "bedrock",
			model:    "us.anthropic.claude-3-5-sonnet-20241022-v2:0",
			input:    3.00,
			output:   15.00,
		},
		{
			name:     "gemini current",
			provider: "google",
			model:    "models/gemini-3.1-pro-preview",
			input:    2.00,
			output:   12.00,
		},
		{
			name:     "gemini dated preview",
			provider: "gemini",
			model:    "gemini-2.5-flash-lite-preview-09-2025",
			input:    0.10,
			output:   0.40,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cost := book.Estimate(tt.provider, tt.model, 1_000_000, 1_000_000)
			if !cost.Estimated || cost.PricingStatus != "priced" {
				t.Fatalf("cost = %#v", cost)
			}
			if cost.Input != tt.input || cost.Output != tt.output {
				t.Fatalf("cost = %#v, want input=%v output=%v", cost, tt.input, tt.output)
			}
		})
	}
}

func TestLoadPriceBookOverlaysConfiguredYAMLGroups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pricing.yaml")
	if err := os.WriteFile(path, []byte(`
currency: USD
source: local-pricing-test
models:
  openai/gpt-4o-mini:
    input_per_1m: 0.20
    output_per_1m: 0.80
groups:
  - input_per_1m: 9.00
    output_per_1m: 11.00
    aliases:
      - internal/private-model
`), 0o600); err != nil {
		t.Fatalf("write pricing file: %v", err)
	}

	book, err := LoadPriceBook(path)
	if err != nil {
		t.Fatalf("LoadPriceBook() error = %v", err)
	}
	if book.Source != "local-pricing-test" {
		t.Fatalf("source = %q", book.Source)
	}

	overridden := book.Estimate("openai", "gpt-4o-mini", 1_000_000, 1_000_000)
	if overridden.Input != 0.20 || overridden.Output != 0.80 {
		t.Fatalf("overridden cost = %#v", overridden)
	}
	private := book.Estimate("gateway", "internal/private-model", 1_000_000, 1_000_000)
	if private.Input != 9.00 || private.Output != 11.00 {
		t.Fatalf("private cost = %#v", private)
	}
	defaulted := book.Estimate("openai", "gpt-4.1-mini", 1_000_000, 1_000_000)
	if defaulted.Input != 0.40 || defaulted.Output != 1.60 {
		t.Fatalf("defaulted cost = %#v", defaulted)
	}
}

func TestTokenProgramAppliesFilters(t *testing.T) {
	program := tokenProgram("prod", "incident-agent", "defenseclaw")
	for _, want := range []string{
		"gen_ai.client.token.usage",
		"filter('deployment.environment', 'prod')",
		"filter('gen_ai.agent.name', 'incident-agent')",
		"filter('service.name', 'defenseclaw')",
		"rollup='sum'",
	} {
		if !strings.Contains(program, want) {
			t.Fatalf("program missing %q: %s", want, program)
		}
	}
}

func TestTokenProgramEscapesFilterValues(t *testing.T) {
	program := tokenProgram("prod\\blue", "agent's\nname", "defenseclaw\tservice")
	for _, want := range []string{
		"filter('deployment.environment', 'prod\\\\blue')",
		"filter('gen_ai.agent.name', 'agent\\'s\\nname')",
		"filter('service.name', 'defenseclaw\\tservice')",
	} {
		if !strings.Contains(program, want) {
			t.Fatalf("program missing %q: %s", want, program)
		}
	}
}
