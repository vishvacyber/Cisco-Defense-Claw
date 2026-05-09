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
	"fmt"
	"os"
	"sort"
	"strings"

	_ "embed"

	"gopkg.in/yaml.v3"
)

const defaultCurrency = "USD"

//go:embed default_pricing.yaml
var defaultPricingYAML []byte

type ModelPrice struct {
	InputPer1M  float64 `yaml:"input_per_1m"  json:"input_per_1m"`
	OutputPer1M float64 `yaml:"output_per_1m" json:"output_per_1m"`
}

type PriceBook struct {
	Currency string                `yaml:"currency" json:"currency"`
	Source   string                `yaml:"source"   json:"source"`
	Models   map[string]ModelPrice `yaml:"models"   json:"models"`
}

// priceBookFile mirrors the YAML schema. Its fields stay exported so yaml.v3
// can populate them without custom unmarshalling.
type priceBookFile struct {
	Currency string                `yaml:"currency" json:"currency"`
	Source   string                `yaml:"source"   json:"source"`
	Models   map[string]ModelPrice `yaml:"models"   json:"models"`
	Groups   []priceGroup          `yaml:"groups"   json:"groups"`
}

type priceGroup struct {
	InputPer1M  float64  `yaml:"input_per_1m"  json:"input_per_1m"`
	OutputPer1M float64  `yaml:"output_per_1m" json:"output_per_1m"`
	Aliases     []string `yaml:"aliases"       json:"aliases"`
}

// DefaultPriceBook contains standard list rates loaded from the embedded YAML
// price book. Operators can override or extend these values with
// DEFENSECLAW_TOKENOMICS_PRICING_FILE.
func DefaultPriceBook() PriceBook {
	book, err := defaultPriceBook()
	if err != nil {
		return PriceBook{
			Currency: defaultCurrency,
			Source:   "embedded_default",
			Models:   map[string]ModelPrice{},
		}
	}
	return book
}

func defaultPriceBook() (PriceBook, error) {
	book, err := parsePriceBook(defaultPricingYAML, "embedded_default")
	if err != nil {
		return PriceBook{}, fmt.Errorf("tokenomics: parse embedded default pricing: %w", err)
	}
	return book, nil
}

func LoadPriceBook(path string) (PriceBook, error) {
	book, err := defaultPriceBook()
	if err != nil {
		return PriceBook{}, err
	}
	if strings.TrimSpace(path) == "" {
		return book, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return PriceBook{}, fmt.Errorf("tokenomics: read pricing file: %w", err)
	}
	overlay, err := parsePriceBook(raw, "configured_file")
	if err != nil {
		return PriceBook{}, fmt.Errorf("tokenomics: parse pricing file: %w", err)
	}
	if overlay.Currency != "" {
		book.Currency = overlay.Currency
	}
	if overlay.Source != "" {
		book.Source = overlay.Source
	}
	if book.Models == nil {
		book.Models = map[string]ModelPrice{}
	}
	for k, v := range overlay.Models {
		book.Models[k] = v
	}
	return normalizePriceBook(book), nil
}

func parsePriceBook(raw []byte, fallbackSource string) (PriceBook, error) {
	var file priceBookFile
	if err := yaml.Unmarshal(raw, &file); err != nil {
		return PriceBook{}, err
	}
	book := PriceBook{
		Currency: file.Currency,
		Source:   file.Source,
		Models:   map[string]ModelPrice{},
	}
	for k, v := range file.Models {
		book.Models[k] = v
	}
	for _, group := range file.Groups {
		price := ModelPrice{
			InputPer1M:  group.InputPer1M,
			OutputPer1M: group.OutputPer1M,
		}
		for _, alias := range group.Aliases {
			if strings.TrimSpace(alias) == "" {
				continue
			}
			book.Models[alias] = price
		}
	}
	if book.Currency == "" {
		book.Currency = defaultCurrency
	}
	if book.Source == "" {
		book.Source = fallbackSource
	}
	return normalizePriceBook(book), nil
}

func normalizePriceBook(book PriceBook) PriceBook {
	normalized := make(map[string]ModelPrice, len(book.Models))
	for k, v := range book.Models {
		if strings.TrimSpace(k) == "" {
			continue
		}
		normalized[normalizePriceKey(k)] = v
	}
	book.Models = normalized
	return book
}

func (b PriceBook) Price(provider, model string) (ModelPrice, bool) {
	if b.Currency == "" {
		b.Currency = defaultCurrency
	}
	if b.Models == nil {
		return ModelPrice{}, false
	}
	keys := []string{
		normalizePriceKey(provider + "/" + model),
		normalizePriceKey(model),
	}
	for _, key := range keys {
		if price, ok := b.Models[key]; ok {
			return price, true
		}
	}
	for key, price := range b.Models {
		for _, candidate := range keys {
			if strings.HasPrefix(candidate, key+"-") || strings.HasPrefix(candidate, key+":") {
				return price, true
			}
		}
	}
	return ModelPrice{}, false
}

func (b PriceBook) Estimate(provider, model string, inputTokens, outputTokens float64) Cost {
	currency := b.Currency
	if currency == "" {
		currency = defaultCurrency
	}
	price, ok := b.Price(provider, model)
	if !ok {
		missing := providerModel(provider, model)
		return Cost{
			Currency:      currency,
			Estimated:     false,
			PricingStatus: "missing",
			MissingModels: []string{missing},
		}
	}
	input := inputTokens / 1_000_000 * price.InputPer1M
	output := outputTokens / 1_000_000 * price.OutputPer1M
	return Cost{
		Total:         round2(input + output),
		Input:         round2(input),
		Output:        round2(output),
		Currency:      currency,
		Estimated:     true,
		PricingStatus: "priced",
	}
}

func combineCosts(currency string, costs ...Cost) Cost {
	if currency == "" {
		currency = defaultCurrency
	}
	out := Cost{
		Currency:      currency,
		Estimated:     true,
		PricingStatus: "priced",
	}
	missing := map[string]struct{}{}
	for _, c := range costs {
		out.Input += c.Input
		out.Output += c.Output
		out.Total += c.Total
		if !c.Estimated || c.PricingStatus == "missing" {
			out.Estimated = false
			out.PricingStatus = "partial"
			for _, m := range c.MissingModels {
				missing[m] = struct{}{}
			}
		}
	}
	out.Input = round2(out.Input)
	out.Output = round2(out.Output)
	out.Total = round2(out.Total)
	for m := range missing {
		out.MissingModels = append(out.MissingModels, m)
	}
	sort.Strings(out.MissingModels)
	if len(costs) == 0 {
		out.PricingStatus = "empty"
	}
	return out
}

func normalizePriceKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "models/")
	return s
}

func providerModel(provider, model string) string {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if provider == "" || provider == "unknown" {
		return model
	}
	if model == "" || model == "unknown" {
		return provider + "/unknown"
	}
	return provider + "/" + model
}
