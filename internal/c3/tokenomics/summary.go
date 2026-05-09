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
	"math"
	"sort"
	"strings"
	"time"
)

type aggregate struct {
	key          string
	agentName    string
	serviceName  string
	environment  string
	provider     string
	model        string
	inputTokens  float64
	outputTokens float64
	otherTokens  float64
}

func BuildResponse(rows []TokenRow, book PriceBook, q Query, realm string) Response {
	now := time.Now().UTC()
	agentAgg := map[string]*aggregate{}
	modelAgg := map[string]*aggregate{}
	tokenMix := map[string]float64{}

	for _, row := range rows {
		tokenType := normalizeTokenType(row.TokenType)
		tokens := row.Tokens
		if tokens < 0 {
			tokens = 0
		}
		tokenMix[tokenType] += tokens

		agentKey := strings.Join([]string{
			clean(row.AgentName), clean(row.ServiceName), clean(row.Environment),
		}, "\x00")
		if _, ok := agentAgg[agentKey]; !ok {
			agentAgg[agentKey] = &aggregate{
				key:         agentKey,
				agentName:   clean(row.AgentName),
				serviceName: clean(row.ServiceName),
				environment: clean(row.Environment),
			}
		}
		addTokens(agentAgg[agentKey], tokenType, tokens)

		modelKey := strings.Join([]string{
			agentKey, clean(row.Provider), clean(row.Model),
		}, "\x00")
		if _, ok := modelAgg[modelKey]; !ok {
			modelAgg[modelKey] = &aggregate{
				key:         agentKey,
				agentName:   clean(row.AgentName),
				serviceName: clean(row.ServiceName),
				environment: clean(row.Environment),
				provider:    clean(row.Provider),
				model:       clean(row.Model),
			}
		}
		addTokens(modelAgg[modelKey], tokenType, tokens)
	}

	modelsByAgentKey := map[string][]ModelSummary{}
	var topModels []ModelSummary
	var allCosts []Cost
	for _, agg := range modelAgg {
		model := modelSummaryFromAggregate(agg, book)
		topModels = append(topModels, model)
		modelsByAgentKey[agg.key] = append(modelsByAgentKey[agg.key], model)
		allCosts = append(allCosts, model.Cost)
	}
	sort.Slice(topModels, func(i, j int) bool { return topModels[i].Tokens > topModels[j].Tokens })
	if len(topModels) > 10 {
		topModels = topModels[:10]
	}

	var topAgents []AgentSummary
	for _, agg := range agentAgg {
		models := modelsByAgentKey[agg.key]
		sort.Slice(models, func(i, j int) bool { return models[i].Tokens > models[j].Tokens })
		topAgents = append(topAgents, AgentSummary{
			AgentName:    agg.agentName,
			ServiceName:  agg.serviceName,
			Environment:  agg.environment,
			Tokens:       round2(agg.inputTokens + agg.outputTokens + agg.otherTokens),
			InputTokens:  round2(agg.inputTokens),
			OutputTokens: round2(agg.outputTokens),
			Cost:         combineModelCosts(book.Currency, models),
			Models:       models,
		})
	}
	sort.Slice(topAgents, func(i, j int) bool { return topAgents[i].Tokens > topAgents[j].Tokens })
	if len(topAgents) > 10 {
		topAgents = topAgents[:10]
	}

	totalTokens := tokenMixTotal(tokenMix)
	mixRows := make([]TokenMixRow, 0, len(tokenMix))
	for tokenType, tokens := range tokenMix {
		if tokens == 0 {
			continue
		}
		mixRows = append(mixRows, TokenMixRow{
			TokenType:  tokenType,
			Tokens:     round2(tokens),
			Percentage: percentage(tokens, totalTokens),
		})
	}
	sort.Slice(mixRows, func(i, j int) bool { return mixRows[i].Tokens > mixRows[j].Tokens })

	totalCost := combineCosts(book.Currency, allCosts...)
	missing := totalCost.MissingModels
	return Response{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   now.Format(time.RFC3339Nano),
		Source:        Source,
		Window: Window{
			Start:       q.Start.UTC().Format(time.RFC3339Nano),
			End:         q.End.UTC().Format(time.RFC3339Nano),
			Resolution:  q.Resolution.String(),
			Environment: q.Environment,
			Agent:       q.Agent,
			Service:     q.Service,
		},
		Summary: Summary{
			TotalTokens:  round2(totalTokens),
			InputTokens:  round2(tokenMix["input"]),
			OutputTokens: round2(tokenMix["output"]),
			ActiveAgents: countActiveAgents(rows),
			Cost:         totalCost,
		},
		TopAgents: topAgents,
		TopModels: topModels,
		TokenMix:  mixRows,
		Pricing: PricingSummary{
			Currency:      firstNonEmpty(book.Currency, defaultCurrency),
			Source:        firstNonEmpty(book.Source, "embedded_default"),
			MissingModels: missing,
		},
		DeepLinks: deepLinks(realm),
	}
}

func addTokens(agg *aggregate, tokenType string, tokens float64) {
	switch tokenType {
	case "input":
		agg.inputTokens += tokens
	case "output":
		agg.outputTokens += tokens
	default:
		agg.otherTokens += tokens
	}
}

func modelSummaryFromAggregate(agg *aggregate, book PriceBook) ModelSummary {
	input := round2(agg.inputTokens)
	output := round2(agg.outputTokens)
	other := round2(agg.otherTokens)
	return ModelSummary{
		Model:        agg.model,
		Provider:     agg.provider,
		AgentName:    agg.agentName,
		ServiceName:  agg.serviceName,
		Environment:  agg.environment,
		Tokens:       round2(input + output + other),
		InputTokens:  input,
		OutputTokens: output,
		Cost:         book.Estimate(agg.provider, agg.model, input, output),
	}
}

func combineModelCosts(currency string, models []ModelSummary) Cost {
	costs := make([]Cost, 0, len(models))
	for _, model := range models {
		costs = append(costs, model.Cost)
	}
	return combineCosts(currency, costs...)
}

func normalizeTokenType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "prompt", "input", "input_tokens":
		return "input"
	case "completion", "output", "output_tokens":
		return "output"
	case "cache", "cached", "cache_read", "cacheread":
		return "cached"
	case "reasoning", "reasoning_tokens":
		return "reasoning"
	case "tool", "tool_tokens":
		return "tool"
	default:
		if strings.TrimSpace(value) == "" {
			return "unknown"
		}
		return strings.ToLower(strings.TrimSpace(value))
	}
}

func tokenMixTotal(m map[string]float64) float64 {
	var total float64
	for _, v := range m {
		total += v
	}
	return total
}

func countActiveAgents(rows []TokenRow) int {
	seen := map[string]struct{}{}
	for _, row := range rows {
		agent := clean(row.AgentName)
		if agent != "unknown" {
			seen[agent] = struct{}{}
		}
	}
	return len(seen)
}

func percentage(part, total float64) float64 {
	if total == 0 {
		return 0
	}
	return round2(part / total * 100)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func clean(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unknown"
	}
	return s
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func deepLinks(realm string) map[string]string {
	realm = strings.TrimSpace(realm)
	if realm == "" {
		realm = "us1"
	}
	return map[string]string{
		"o11y_agents":    "https://app." + realm + ".observability.splunkcloud.com/#/apm/agents",
		"trace_analyzer": "https://app." + realm + ".observability.splunkcloud.com/#/apm/traces",
	}
}
