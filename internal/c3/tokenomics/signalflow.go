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
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultRealm      = "us1"
	defaultResolution = time.Minute
)

type SignalFlowClient struct {
	realm      string
	token      string
	endpoint   string
	httpClient *http.Client
}

func NewSignalFlowClient(realm, token, endpoint string) *SignalFlowClient {
	if strings.TrimSpace(realm) == "" {
		realm = defaultRealm
	}
	return &SignalFlowClient{
		realm:    realm,
		token:    token,
		endpoint: endpoint,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

func (c *SignalFlowClient) QueryTokens(ctx context.Context, q Query) ([]TokenRow, error) {
	if strings.TrimSpace(c.token) == "" {
		return nil, fmt.Errorf("tokenomics: Splunk O11y token is required")
	}
	if q.Resolution <= 0 {
		q.Resolution = defaultResolution
	}
	program := tokenProgram(q.Environment, q.Agent, q.Service)
	events, err := c.execute(ctx, program, q)
	if err != nil {
		return nil, err
	}
	return tokenRowsFromEvents(events), nil
}

func (c *SignalFlowClient) execute(ctx context.Context, program string, q Query) (*signalFlowEvents, error) {
	endpoint := strings.TrimSpace(c.endpoint)
	if endpoint == "" {
		realm := strings.TrimSpace(c.realm)
		if realm == "" {
			realm = defaultRealm
		}
		endpoint = "https://stream." + realm + ".signalfx.com/v2/signalflow/execute"
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("tokenomics: parse SignalFlow endpoint: %w", err)
	}
	params := u.Query()
	params.Set("start", strconv.FormatInt(q.Start.UnixMilli(), 10))
	params.Set("stop", strconv.FormatInt(q.End.UnixMilli(), 10))
	params.Set("resolution", strconv.FormatInt(q.Resolution.Milliseconds(), 10))
	u.RawQuery = params.Encode()

	body, _ := json.Marshal(map[string]string{"programText": program})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("tokenomics: create SignalFlow request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-SF-Token", c.token)

	client := c.httpClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("tokenomics: execute SignalFlow: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("tokenomics: SignalFlow returned %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	events, err := parseSignalFlowSSEUntil(resp.Body, signalFlowTargetTimestamp(q.End, q.Resolution))
	if err != nil {
		return nil, err
	}
	return events, nil
}

func signalFlowTargetTimestamp(end time.Time, resolution time.Duration) int64 {
	if resolution <= 0 || end.IsZero() {
		return 0
	}
	resolutionMS := resolution.Milliseconds()
	if resolutionMS <= 0 {
		return 0
	}
	endMS := end.UnixMilli()
	// Stop on the last complete SignalFlow bucket inside the requested window.
	// Rounding up would wait for a bucket after end and can hang the stream.
	return (endMS / resolutionMS) * resolutionMS
}

func tokenProgram(environment, agent, service string) string {
	dims := []string{
		"gen_ai.agent.name",
		"gen_ai.provider.name",
		"gen_ai.request.model",
		"gen_ai.token.type",
		"service.name",
		"deployment.environment",
	}
	filters := []string{
		"filter('gen_ai.operation.name', 'chat')",
	}
	if environment != "" {
		filters = append(filters, fmt.Sprintf("filter('deployment.environment', '%s')", escapeSignalFlow(environment)))
	}
	if agent != "" {
		filters = append(filters, fmt.Sprintf("filter('gen_ai.agent.name', '%s')", escapeSignalFlow(agent)))
	}
	if service != "" {
		filters = append(filters, fmt.Sprintf("filter('service.name', '%s')", escapeSignalFlow(service)))
	}
	return fmt.Sprintf(
		"A = data('gen_ai.client.token.usage', filter=%s, rollup='sum').sum(by=%s).publish(label='tokens')",
		strings.Join(filters, " and "),
		signalFlowList(dims),
	)
}

func signalFlowList(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, "'"+escapeSignalFlow(value)+"'")
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func escapeSignalFlow(s string) string {
	replacer := strings.NewReplacer(
		"\\", "\\\\",
		"'", "\\'",
		"\n", "\\n",
		"\r", "\\r",
		"\t", "\\t",
	)
	return replacer.Replace(s)
}

type signalFlowEvents struct {
	Metadata map[string]map[string]any
	Values   map[string]float64
}

func parseSignalFlowSSE(r io.Reader) (*signalFlowEvents, error) {
	return parseSignalFlowSSEUntil(r, 0)
}

func parseSignalFlowSSEUntil(r io.Reader, targetLogicalTimestampMs int64) (*signalFlowEvents, error) {
	out := &signalFlowEvents{
		Metadata: map[string]map[string]any{},
		Values:   map[string]float64{},
	}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var eventType string
	var dataLines []string
	flush := func() (bool, error) {
		if len(dataLines) == 0 {
			eventType = ""
			return false, nil
		}
		data := strings.Join(dataLines, "\n")
		switch eventType {
		case "metadata", "metadata-message":
			msg, err := decodeMetadataMessage([]byte(data))
			if err != nil {
				return false, err
			}
			if msg.TSID != "" {
				out.Metadata[msg.TSID] = msg.Properties
			}
		case "data", "data-message":
			msg, err := decodeDataMessage([]byte(data))
			if err != nil {
				return false, err
			}
			for _, item := range msg.Data {
				out.Values[item.TSID] += anyFloat(item.Value)
			}
			if targetLogicalTimestampMs > 0 && msg.LogicalTimestampMs >= targetLogicalTimestampMs {
				return true, nil
			}
		case "control-message":
			if signalFlowControlStreamDone([]byte(data)) {
				return true, nil
			}
		case "error", "error-message", "abort", "abort-message":
			return false, decodeStreamError([]byte(data))
		}
		eventType = ""
		dataLines = nil
		return false, nil
	}

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			done, err := flush()
			if err != nil {
				return nil, err
			}
			if done {
				return out, nil
			}
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("tokenomics: read SignalFlow stream: %w", err)
	}
	if _, err := flush(); err != nil {
		return nil, err
	}
	return out, nil
}

type signalFlowMetadataMessage struct {
	TSID       string         `json:"tsId"`
	Properties map[string]any `json:"properties"`
}

type signalFlowDataMessage struct {
	LogicalTimestampMs int64 `json:"logicalTimestampMs"`
	Data               []struct {
		TSID  string `json:"tsId"`
		Value any    `json:"value"`
	} `json:"data"`
}

type signalFlowControlMessage struct {
	Event string `json:"event"`
}

type signalFlowErrorMessage struct {
	Error   string `json:"error"`
	Message string `json:"message"`
	Code    string `json:"code"`
}

func decodeMetadataMessage(raw []byte) (signalFlowMetadataMessage, error) {
	var msg signalFlowMetadataMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return msg, fmt.Errorf("tokenomics: parse SignalFlow metadata: %w", err)
	}
	if msg.TSID != "" {
		return msg, nil
	}
	var wrapped struct {
		Message signalFlowMetadataMessage `json:"message"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return msg, fmt.Errorf("tokenomics: parse wrapped SignalFlow metadata: %w", err)
	}
	return wrapped.Message, nil
}

func decodeDataMessage(raw []byte) (signalFlowDataMessage, error) {
	var msg signalFlowDataMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return msg, fmt.Errorf("tokenomics: parse SignalFlow data: %w", err)
	}
	if len(msg.Data) > 0 || msg.LogicalTimestampMs > 0 {
		return msg, nil
	}
	var wrapped struct {
		Message signalFlowDataMessage `json:"message"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return msg, fmt.Errorf("tokenomics: parse wrapped SignalFlow data: %w", err)
	}
	return wrapped.Message, nil
}

func signalFlowControlStreamDone(raw []byte) bool {
	var msg signalFlowControlMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		var wrapped struct {
			Message signalFlowControlMessage `json:"message"`
		}
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			return false
		}
		msg = wrapped.Message
	}
	switch strings.ToUpper(strings.TrimSpace(msg.Event)) {
	case "JOB_STOP", "JOB_END", "JOB_DONE", "STREAM_STOP", "STREAM_END":
		return true
	default:
		return false
	}
}

func decodeStreamError(raw []byte) error {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("tokenomics: parse SignalFlow stream error: %w", err)
	}
	msg := signalFlowErrorFromMap(payload)
	if nested, ok := payload["message"].(map[string]any); ok {
		nestedMsg := signalFlowErrorFromMap(nested)
		if nestedMsg.Message != "" || nestedMsg.Error != "" || nestedMsg.Code != "" {
			msg = nestedMsg
		}
	}
	detail := firstNonEmpty(msg.Message, msg.Error, strings.TrimSpace(string(raw)))
	if msg.Code != "" {
		return fmt.Errorf("tokenomics: SignalFlow stream error %s: %s", msg.Code, detail)
	}
	return fmt.Errorf("tokenomics: SignalFlow stream error: %s", detail)
}

func signalFlowErrorFromMap(payload map[string]any) signalFlowErrorMessage {
	if payload == nil {
		return signalFlowErrorMessage{}
	}
	return signalFlowErrorMessage{
		Error:   stringValue(payload["error"]),
		Message: stringValue(payload["message"]),
		Code:    stringValue(payload["code"]),
	}
}

func stringValue(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case fmt.Stringer:
		return strings.TrimSpace(x.String())
	default:
		return ""
	}
}

func tokenRowsFromEvents(events *signalFlowEvents) []TokenRow {
	if events == nil {
		return nil
	}
	rows := make([]TokenRow, 0, len(events.Values))
	for tsID, tokens := range events.Values {
		props := events.Metadata[tsID]
		if tokens == 0 {
			continue
		}
		rows = append(rows, TokenRow{
			AgentName:   stringProp(props, "gen_ai.agent.name"),
			ServiceName: stringProp(props, "service.name"),
			Environment: stringProp(props, "deployment.environment"),
			Provider:    stringProp(props, "gen_ai.provider.name"),
			Model:       stringProp(props, "gen_ai.request.model"),
			TokenType:   stringProp(props, "gen_ai.token.type"),
			Tokens:      tokens,
		})
	}
	return rows
}

func stringProp(props map[string]any, key string) string {
	if props == nil {
		return "unknown"
	}
	if v, ok := props[key]; ok {
		s := strings.TrimSpace(fmt.Sprint(v))
		if s != "" {
			return s
		}
	}
	return "unknown"
}

func anyFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		// Defensive fallback for proxies that serialize numeric SSE values as
		// strings; native SignalFlow responses should be numeric.
		f, _ := strconv.ParseFloat(x, 64)
		return f
	default:
		return 0
	}
}
