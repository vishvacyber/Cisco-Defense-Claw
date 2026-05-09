# C3 Agent Tokenomics Endpoint

DefenseClaw exposes a read-only C3/BFF endpoint for agent-level token economics:

```http
GET /v1/c3/agent-tokenomics/summary
```

The endpoint consumes existing Splunk Observability data from
`gen_ai.client.token.usage`.

## Configuration

No new Splunk O11y setup is required when DefenseClaw is already exporting
OTel metrics. The endpoint reuses the existing OTel exporter configuration:

- `otel.headers.X-SF-Token` with `${SPLUNK_ACCESS_TOKEN}` expansion
- the Splunk O11y token already persisted in DefenseClaw's `.env`
- the configured DefenseClaw gateway token for API authentication

For a new environment, `defenseclaw setup splunk --o11y` is still the normal
way to create that existing OTel configuration. It is not a tokenomics-specific
step.

Tokenomics-specific optional override:

| Variable | Purpose |
|----------|---------|
| `DEFENSECLAW_TOKENOMICS_PRICING_FILE` | YAML/JSON model pricing override |

Development and test-only overrides:

| Variable | Purpose |
|----------|---------|
| `DEFENSECLAW_O11Y_REALM` | Alternative realm env var |
| `DEFENSECLAW_SIGNALFLOW_ENDPOINT` | Test or proxy endpoint for SignalFlow execute |

The endpoint infers the realm from configured OTLP endpoints when possible.

## API

```bash
curl -s \
  -H "X-DefenseClaw-Token: <configured-gateway-token>" \
  "http://127.0.0.1:18970/v1/c3/agent-tokenomics/summary?window=-8d&environment=production&service=defenseclaw" \
  | jq .
```

Query parameters:

| Parameter | Example | Description |
|-----------|---------|-------------|
| `start` | `2026-05-01T00:00:00Z` | RFC3339 or Unix milliseconds |
| `end` | `2026-05-09T00:00:00Z` | RFC3339 or Unix milliseconds |
| `window` | `-8d`, `24h` | Relative window ending at `end` or now |
| `resolution` | `1m`, `5m` | SignalFlow query resolution |
| `environment` | `production` | Filters `deployment.environment` |
| `agent` | `incident-agent` | Filters `gen_ai.agent.name` |
| `service` | `defenseclaw` | Filters `service.name` |
| `realm` | `us1` | Overrides realm for this request |

Response fields:

- `summary.total_tokens`, `input_tokens`, `output_tokens`
- `summary.cost.total`, `input`, `output`
- `top_agents[]` grouped by `gen_ai.agent.name`, `service.name`, and `deployment.environment`
- `top_models[]` grouped by agent, service, environment, provider, and model
- `token_mix[]` grouped by `gen_ai.token.type`

Cost is derived from token counts and model prices. The embedded default YAML
price book at `internal/c3/tokenomics/default_pricing.yaml` covers current
standard token rates for common OpenAI/Azure OpenAI,
Anthropic/Bedrock-style Claude, and Google Gemini model identifiers, including
provider-qualified aliases such as `openai/gpt-4o-mini`,
`us.anthropic.claude-3-5-sonnet-20241022-v2:0`, and
`models/gemini-3.1-pro-preview`.

Unknown model pricing does not fail the endpoint; it returns
`pricing_status: partial` and lists missing models under
`pricing.missing_models`. Use `DEFENSECLAW_TOKENOMICS_PRICING_FILE` for private
models, OpenRouter catalogs, regional contract pricing, batch/flex/priority
rates, prompt-cache pricing, prompt-length tiers, image/audio modality pricing,
or tool fees that are not represented in the basic input/output token metric.

## Local Synthetic Verification

Run the smoke test without real Splunk O11y credentials:

```bash
scripts/c3-tokenomics-smoke.sh
```

The script starts:

1. A fixture-backed mock SignalFlow SSE endpoint.
2. A temporary DefenseClaw sidecar using `DEFENSECLAW_HOME`.
3. A `curl` call to `/v1/c3/agent-tokenomics/summary`.
4. `jq` assertions against the returned C3 JSON contract.

Expected summary from the synthetic fixture. The smoke script computes these
values from its fixture rows before asserting the JSON response:

```json
{
  "total_tokens": 3763023,
  "input_tokens": 3012345,
  "output_tokens": 750678,
  "active_agents": 2,
  "cost": {
    "total": 1.4,
    "input": 0.7,
    "output": 0.7,
    "currency": "USD",
    "estimated": true,
    "pricing_status": "priced"
  }
}
```

The script prints the response JSON path so the payload can be inspected:

```bash
jq '.summary, .top_agents, .top_models, .pricing' /tmp/defenseclaw-c3-tokenomics.*/response.json
```

## Pricing Override

Use a YAML or JSON file. The file overlays the embedded defaults, so operators
can add private models or override selected provider rates without copying the
entire default price book.

```yaml
currency: USD
source: local-pricing-2026-05
models:
  openai/gpt-4o-mini:
    input_per_1m: 0.15
    output_per_1m: 0.60
  anthropic/claude-sonnet-4-5:
    input_per_1m: 3.00
    output_per_1m: 15.00
groups:
  - input_per_1m: 0.20
    output_per_1m: 0.80
    aliases:
      - internal/private-agent-model
      - gateway/private-agent-model
```

Then:

```bash
export DEFENSECLAW_TOKENOMICS_PRICING_FILE=/path/to/pricing.yaml
```

## Splunk O11y Checks

For direct O11y API checks, export the same token in your shell or source the
DefenseClaw `.env` that `setup splunk` wrote:

```bash
export SPLUNK_ACCESS_TOKEN='<dev-or-service-token>'
```

Verify the token and org:

```bash
curl -s \
  -H "X-SF-TOKEN: $SPLUNK_ACCESS_TOKEN" \
  -H "Content-Type: application/json" \
  https://api.us1.signalfx.com/v2/organization \
  | jq .
```

Confirm the token metric exists:

```bash
curl -s \
  -H "X-SF-TOKEN: $SPLUNK_ACCESS_TOKEN" \
  "https://api.us1.signalfx.com/v2/metric/gen_ai.client.token.usage" \
  | jq .
```
