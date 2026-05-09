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
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAgentNameFromRequestUsesHeader(t *testing.T) {
	t.Setenv("DEFENSECLAW_AGENT_NAME", "env-agent")
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("X-Gen-AI-Agent-Name", "header-agent")

	if got := agentNameFromRequest(req); got != "header-agent" {
		t.Fatalf("agentNameFromRequest() = %q, want header-agent", got)
	}
}

func TestDefaultAgentNameUsesEnvFallback(t *testing.T) {
	t.Setenv("DEFENSECLAW_AGENT_NAME", "env-agent")
	t.Setenv("OPENCLAW_AGENT_NAME", "")

	if got := defaultAgentName(); got != "env-agent" {
		t.Fatalf("defaultAgentName() = %q, want env-agent", got)
	}
}

func TestGetActiveAgentUsesRunIDAndSessionKey(t *testing.T) {
	t.Setenv("DEFENSECLAW_AGENT_NAME", "fallback-agent")
	router := &EventRouter{
		activeAgentSpans: map[string]*activeAgent{
			"run-a": {
				ctx:        context.Background(),
				agentName:  "agent-a",
				sessionKey: "session-a",
			},
			"run-b": {
				ctx:        context.Background(),
				agentName:  "agent-b",
				sessionKey: "session-b",
			},
		},
	}

	if _, got := router.getActiveAgent("run-b", ""); got != "agent-b" {
		t.Fatalf("runId lookup = %q, want agent-b", got)
	}
	if _, got := router.getActiveAgent("", "session-a"); got != "agent-a" {
		t.Fatalf("sessionKey lookup = %q, want agent-a", got)
	}
	if _, got := router.getActiveAgent("", ""); got != "fallback-agent" {
		t.Fatalf("ambiguous lookup = %q, want fallback-agent", got)
	}
}
