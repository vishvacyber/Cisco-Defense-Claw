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
	"context"
	"time"
)

const (
	SchemaVersion = "c3.agent_tokenomics.v1"
	Source        = "splunk_o11y_signalflow"
)

// Queryer returns existing token telemetry from Splunk Observability.
type Queryer interface {
	QueryTokens(ctx context.Context, q Query) ([]TokenRow, error)
}

// Query scopes the O11y request for the C3 tokenomics view.
type Query struct {
	Start       time.Time
	End         time.Time
	Environment string
	Agent       string
	Service     string
	Resolution  time.Duration
}

// TokenRow is the normalized shape consumed by the C3 aggregation layer.
// Values come from existing gen_ai.client.token.usage telemetry.
type TokenRow struct {
	AgentName   string
	ServiceName string
	Environment string
	Provider    string
	Model       string
	TokenType   string
	Tokens      float64
}

type Response struct {
	SchemaVersion string            `json:"schema_version"`
	GeneratedAt   string            `json:"generated_at"`
	Source        string            `json:"source"`
	Window        Window            `json:"window"`
	Summary       Summary           `json:"summary"`
	TopAgents     []AgentSummary    `json:"top_agents"`
	TopModels     []ModelSummary    `json:"top_models"`
	TokenMix      []TokenMixRow     `json:"token_mix"`
	Pricing       PricingSummary    `json:"pricing"`
	DeepLinks     map[string]string `json:"deep_links"`
}

type Window struct {
	Start       string `json:"start"`
	End         string `json:"end"`
	Resolution  string `json:"resolution,omitempty"`
	Environment string `json:"environment,omitempty"`
	Agent       string `json:"agent,omitempty"`
	Service     string `json:"service,omitempty"`
}

type Summary struct {
	TotalTokens  float64 `json:"total_tokens"`
	InputTokens  float64 `json:"input_tokens"`
	OutputTokens float64 `json:"output_tokens"`
	ActiveAgents int     `json:"active_agents"`
	Cost         Cost    `json:"cost"`
}

type AgentSummary struct {
	AgentName    string         `json:"agent_name"`
	ServiceName  string         `json:"service_name"`
	Environment  string         `json:"environment"`
	Connector    string         `json:"connector,omitempty"`
	Tokens       float64        `json:"tokens"`
	InputTokens  float64        `json:"input_tokens"`
	OutputTokens float64        `json:"output_tokens"`
	Cost         Cost           `json:"cost"`
	Models       []ModelSummary `json:"models"`
}

type ModelSummary struct {
	Model        string  `json:"model"`
	Provider     string  `json:"provider"`
	AgentName    string  `json:"agent_name,omitempty"`
	ServiceName  string  `json:"service_name,omitempty"`
	Environment  string  `json:"environment,omitempty"`
	Tokens       float64 `json:"tokens"`
	InputTokens  float64 `json:"input_tokens"`
	OutputTokens float64 `json:"output_tokens"`
	Cost         Cost    `json:"cost"`
}

type TokenMixRow struct {
	TokenType  string  `json:"token_type"`
	Tokens     float64 `json:"tokens"`
	Percentage float64 `json:"percentage"`
}

type Cost struct {
	Total         float64  `json:"total"`
	Input         float64  `json:"input"`
	Output        float64  `json:"output"`
	Currency      string   `json:"currency"`
	Estimated     bool     `json:"estimated"`
	PricingStatus string   `json:"pricing_status"`
	MissingModels []string `json:"missing_models,omitempty"`
}

type PricingSummary struct {
	Currency      string   `json:"currency"`
	Source        string   `json:"source"`
	MissingModels []string `json:"missing_models,omitempty"`
}
