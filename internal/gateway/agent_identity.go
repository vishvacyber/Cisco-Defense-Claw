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
	"net/http"
	"os"
	"strings"
)

const fallbackAgentName = "openclaw"

func defaultAgentName() string {
	for _, env := range []string{"DEFENSECLAW_AGENT_NAME", "OPENCLAW_AGENT_NAME"} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			return v
		}
	}
	return fallbackAgentName
}

func agentNameFromRequest(r *http.Request) string {
	if v := agentNameHeaderHint(r); v != "" {
		return v
	}
	return defaultAgentName()
}

func agentNameHeaderHint(r *http.Request) string {
	if r != nil {
		for _, header := range []string{
			"X-Gen-AI-Agent-Name",
			"X-Agent-Name",
			"X-OpenClaw-Agent",
			"X-DefenseClaw-Agent-Name",
		} {
			if v := strings.TrimSpace(r.Header.Get(header)); v != "" {
				return v
			}
		}
	}
	return ""
}

func cleanAgentName(name string) string {
	if v := strings.TrimSpace(name); v != "" {
		return v
	}
	return defaultAgentName()
}
