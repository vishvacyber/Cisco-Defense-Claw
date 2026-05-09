#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

need() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "missing required command: $1" >&2
    exit 1
  fi
}

need curl
need go
need jq
need node
need python3

pick_port() {
  python3 - <<'PY'
import socket

s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
}

workdir="$(mktemp -d "${TMPDIR:-/tmp}/defenseclaw-c3-tokenomics.XXXXXX")"
api_port="${DEFENSECLAW_SMOKE_API_PORT:-$(pick_port)}"
proxy_port="${DEFENSECLAW_SMOKE_PROXY_PORT:-$(pick_port)}"
signalflow_port="${DEFENSECLAW_SMOKE_SIGNALFLOW_PORT:-$(pick_port)}"
token="${DEFENSECLAW_SMOKE_TOKEN:-local-smoke-token}"

cleanup() {
  if [[ -n "${sidecar_pid:-}" ]]; then
    kill "$sidecar_pid" >/dev/null 2>&1 || true
  fi
  if [[ -n "${signalflow_pid:-}" ]]; then
    kill "$signalflow_pid" >/dev/null 2>&1 || true
  fi
  if [[ "${DEFENSECLAW_SMOKE_CLEANUP:-0}" == "1" ]]; then
    rm -rf "$workdir"
  fi
}
trap cleanup EXIT

export DEFENSECLAW_HOME="$workdir/home"
mkdir -p "$DEFENSECLAW_HOME"

cat >"$DEFENSECLAW_HOME/config.yaml" <<YAML
data_dir: $workdir
audit_db: $workdir/audit.db
quarantine_dir: $workdir/quarantine
plugin_dir: $workdir/plugins
policy_dir: $workdir/policies
environment: production

gateway:
  host: 127.0.0.1
  port: $proxy_port
  token: $token
  api_port: $api_port
  watcher:
    enabled: false

guardrail:
  enabled: false

otel:
  enabled: false
  headers:
    X-SF-Token: "\${SPLUNK_ACCESS_TOKEN}"
YAML

fixture="$workdir/fixture.json"
cat >"$fixture" <<'JSON'
{
  "series": [
    {
      "tsId": "incident-input",
      "value": 2012345,
      "properties": {
        "gen_ai.agent.name": "incident-agent",
        "gen_ai.provider.name": "openai",
        "gen_ai.request.model": "gpt-4o-mini",
        "gen_ai.token.type": "input",
        "service.name": "defenseclaw",
        "deployment.environment": "production"
      }
    },
    {
      "tsId": "incident-output",
      "value": 500678,
      "properties": {
        "gen_ai.agent.name": "incident-agent",
        "gen_ai.provider.name": "openai",
        "gen_ai.request.model": "gpt-4o-mini",
        "gen_ai.token.type": "output",
        "service.name": "defenseclaw",
        "deployment.environment": "production"
      }
    },
    {
      "tsId": "triage-input",
      "value": 1000000,
      "properties": {
        "gen_ai.agent.name": "triage-agent",
        "gen_ai.provider.name": "openai",
        "gen_ai.request.model": "gpt-4.1-mini",
        "gen_ai.token.type": "input",
        "service.name": "defenseclaw",
        "deployment.environment": "production"
      }
    },
    {
      "tsId": "triage-output",
      "value": 250000,
      "properties": {
        "gen_ai.agent.name": "triage-agent",
        "gen_ai.provider.name": "openai",
        "gen_ai.request.model": "gpt-4.1-mini",
        "gen_ai.token.type": "output",
        "service.name": "defenseclaw",
        "deployment.environment": "production"
      }
    }
  ]
}
JSON

cat >"$workdir/mock-signalflow.cjs" <<'JS'
const fs = require("fs");
const http = require("http");

const port = Number(process.env.PORT || "18090");
const fixture = JSON.parse(fs.readFileSync(process.env.FIXTURE, "utf8"));

function writeEvent(res, event, payload) {
  res.write(`event: ${event}\n`);
  res.write(`data: ${JSON.stringify(payload)}\n\n`);
}

const server = http.createServer((req, res) => {
  if (req.method !== "POST") {
    res.writeHead(405);
    res.end("method not allowed");
    return;
  }
  let body = "";
  req.on("data", chunk => { body += chunk; });
  req.on("end", () => {
    res.writeHead(200, {
      "Content-Type": "text/event-stream",
      "Cache-Control": "no-cache"
    });
    for (const {tsId, properties} of fixture.series) {
      writeEvent(res, "metadata", { tsId, properties });
    }
    writeEvent(res, "data", { data: fixture.series.map(({tsId, value}) => ({tsId, value})) });
    res.end();
    console.error(`[mock-signalflow] served ${req.url} ${body}`);
  });
});

server.listen(port, "127.0.0.1", () => {
  console.error(`[mock-signalflow] listening on http://127.0.0.1:${port}`);
});
JS

PORT="$signalflow_port" FIXTURE="$fixture" node "$workdir/mock-signalflow.cjs" >"$workdir/mock-signalflow.log" 2>&1 &
signalflow_pid="$!"

export SPLUNK_ACCESS_TOKEN="synthetic-token"
export DEFENSECLAW_SIGNALFLOW_ENDPOINT="http://127.0.0.1:$signalflow_port/v2/signalflow/execute"

(cd "$ROOT" && go run ./cmd/defenseclaw --host 127.0.0.1 --port "$proxy_port") >"$workdir/sidecar.log" 2>&1 &
sidecar_pid="$!"

for _ in $(seq 1 90); do
  if curl -fsS "http://127.0.0.1:$api_port/health" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

if ! curl -fsS "http://127.0.0.1:$api_port/health" >/dev/null 2>&1; then
  echo "sidecar API did not become healthy; logs follow" >&2
  sed -n '1,200p' "$workdir/sidecar.log" >&2 || true
  exit 1
fi

response="$workdir/response.json"
curl -fsS \
  -H "X-DefenseClaw-Token: $token" \
  "http://127.0.0.1:$api_port/v1/c3/agent-tokenomics/summary?window=30m&resolution=1m&environment=production&service=defenseclaw" \
  | tee "$response" >/dev/null

read -r expected_total expected_input expected_output expected_cost_total <<EOF
$(python3 - "$fixture" <<'PY'
import json
import sys

fixture = json.load(open(sys.argv[1]))
prices = {
    ("gpt-4o-mini", "input"): 0.15,
    ("gpt-4o-mini", "output"): 0.60,
    ("gpt-4.1-mini", "input"): 0.40,
    ("gpt-4.1-mini", "output"): 1.60,
}
total = 0
input_tokens = 0
output_tokens = 0
cost = 0.0
for row in fixture["series"]:
    value = row["value"]
    props = row["properties"]
    token_type = props["gen_ai.token.type"]
    model = props["gen_ai.request.model"]
    total += value
    if token_type == "input":
        input_tokens += value
    if token_type == "output":
        output_tokens += value
    cost += value / 1_000_000 * prices[(model, token_type)]
print(total, input_tokens, output_tokens, round(cost, 2))
PY
)
EOF

jq -e '
  def agents: [.top_agents[].agent_name];
  .schema_version == "c3.agent_tokenomics.v1" and
  .source == "splunk_o11y_signalflow" and
  .window.environment == "production" and
  .window.service == "defenseclaw" and
  .summary.total_tokens == $expected_total and
  .summary.input_tokens == $expected_input and
  .summary.output_tokens == $expected_output and
  .summary.active_agents == 2 and
  .summary.cost.total == $expected_cost_total and
  .summary.cost.pricing_status == "priced" and
  .pricing.source == "embedded_default" and
  (agents | index("incident-agent") != null) and
  (agents | index("triage-agent") != null)
' \
  --argjson expected_total "$expected_total" \
  --argjson expected_input "$expected_input" \
  --argjson expected_output "$expected_output" \
  --argjson expected_cost_total "$expected_cost_total" \
  "$response" >/dev/null

echo "C3 tokenomics synthetic smoke test passed"
echo "Response JSON: $response"
jq '{summary, top_agents, top_models, token_mix, pricing}' "$response"
