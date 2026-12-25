# OpenRouter endpoint-host lifecycle audit — 2026-12-24

This file records why publisher-native lifecycle state is applied to a small
number of OpenRouter routes only after the route's actual endpoint hosts have
been inspected. A `provider/model` namespace is not sufficient evidence that
the namespace's publisher is the endpoint host.

## Full endpoint-host snapshot

The endpoint API was queried for all **398** exact IDs in
[`openrouter-tool-models-live-2026-12-24.json`](openrouter-tool-models-live-2026-12-24.json).
The full provider names, endpoint names/model IDs, status values, and per-route
errors are preserved in
[`openrouter-endpoint-hosts-live-2026-12-24.json`](openrouter-endpoint-hosts-live-2026-12-24.json).
The capture time was `2026-12-25T00:20:38Z`, which is
`2026-12-24 17:20:38` in `America/Denver`. **395** exact routes returned
endpoint metadata, **3** returned HTTP 404, and **92** distinct
`provider_name` values were seen. A 404 is an unresolved host identity, not
proof that the route is deprecated or deleted.

The three endpoint-detail 404s were:

- `openai/gpt-5.6-cyber`
- `thinkingmachines/inkling-small`
- `google/gemini-2.5-pro-preview`

The last two also have OpenRouter-owned future/past `expiration_date` values
in the original model snapshot and remain excluded by that route-level rule.
The `openai/gpt-5.6-cyber` host identity remains unresolved; do not infer a
publisher lifecycle from its `openai/` namespace.

## Sources and rule

- OpenRouter's [Models API](https://openrouter.ai/docs/api_reference/models)
  lists route metadata, including `expiration_date`.
- OpenRouter's [Get Model Endpoints API](https://openrouter.ai/docs/api/api-reference/endpoints/get-model-endpoints)
  returns the current endpoints for an exact `author/model` route, including
  `provider_name`.
- Mistral's [model lifecycle overview](https://docs.mistral.ai/getting-started/models/models_overview/)
  defines `Deprecated` as a model whose retirement has been announced while
  requests remain callable until the retirement date. Its
  [model/deprecation table](https://docs.mistral.ai/models/) listed
  `mistral-large-2512` and `mistral-medium-3-5` as deprecated on 2026-10-31,
  with retirement scheduled for 2027-04-30.
- Amazon Bedrock's [Mistral Large 3 model card](https://docs.aws.amazon.com/bedrock/latest/userguide/model-parameters-mistral-large-3.html)
  / lifecycle metadata reports its Bedrock deployment Active, with no EOL
  date. That is a separate serving surface from Mistral's native API.

AgentBus applies the Mistral native deprecation state to an OpenRouter route
only if the route's endpoint response contains one or more endpoints and every
endpoint's `provider_name` is `Mistral`. If any other provider is present, the
route remains eligible (subject to OpenRouter's own `expiration_date`). If
the endpoint lookup fails or returns no endpoints, AgentBus does not guess:
the route remains eligible under OpenRouter's route-owned expiry rule.

The check is performed at model-list time and is deliberately fail-open. It
does not persist a host identity as a permanent claim; hosting can change.

## Exact routes inspected

The endpoint API was queried for these candidate route IDs on 2026-12-24:

| Exact OpenRouter route ID | Endpoint `provider_name` values observed | Selection decision | Reason |
|---|---|---|---|
| `mistralai/mistral-medium-3-5` | `Mistral` | Exclude | Exact native model is deprecated; all current route endpoints are Mistral. |
| `mistralai/mistral-medium-3-5:batch` | `Mistral` | Exclude | Exact native model is deprecated; all current route endpoints are Mistral. |
| `mistralai/mistral-large-2512:batch` | `Mistral` | Exclude | Exact native model is deprecated; all current route endpoints are Mistral. |
| `mistralai/mistral-large-2512` | `Mistral`, `Amazon Bedrock` | Keep | Mistral's endpoint is deprecated, but the same OpenRouter route has an independent Bedrock endpoint; Bedrock reports the model Active. |

The following routes were specifically checked as counterexamples to a
namespace-prefix rule:

| Exact OpenRouter route ID | Endpoint `provider_name` values observed | Selection decision | Reason |
|---|---|---|---|
| `mistralai/mistral-small-3.2-24b-instruct` | `DeepInfra`, `Parasail` | Keep | The current route is not hosted by Mistral. |
| `mistralai/mistral-nemo` | `DeepInfra`, `Io Net`, `NextBit`, `Parasail` | Keep | The current route is not hosted by Mistral. |

## QwenCloud and NVIDIA NIM lifecycle notices

The same endpoint method was used to check the exact OpenRouter routes against
the two platform-specific retirement notices found during this audit. The
provider name must match the actual serving platform; a namespace prefix alone
does not establish it.

### QwenCloud

QwenCloud's [retirement notice for selected legacy Qwen3.5 models](https://docs.qwencloud.com/changelog/model-deprecations/qwen3.5-legacy-models)
names `qwen3.5-plus`, `qwen3.5-plus-2026-02-15`,
`qwen3.5-plus-2026-04-20`, and `qwen3.5-397b-a17b`. It sets End of Marketing
to 2026-11-18 and final decommissioning to 2027-01-19 10:00 UTC+8. QwenCloud's
[retirement policy](https://docs.qwencloud.com/changelog/model-deprecation)
separates the initial retirement announcement/new-user restriction, End of
Marketing, and End of Service.

| Exact OpenRouter route ID | Endpoint `provider_name` values observed | Decision | Reason |
|---|---|---|---|
| `qwen/qwen3.5-plus-20260420` | `Alibaba` | Keep | The slug is a date-compressed form that may correspond to QwenCloud's `qwen3.5-plus-2026-04-20`, but it is not a literal ID match and the serving endpoint is Alibaba, not QwenCloud. Do not transfer QwenCloud's account-pool retirement without exact host/model evidence. |
| `qwen/qwen3.5-plus-02-15` | `Alibaba` | Keep | The notice names `qwen3.5-plus-2026-02-15`; the route slug is abbreviated and its endpoint host is Alibaba, not QwenCloud. |
| `qwen/qwen3.5-397b-a17b` | `Alibaba`, `DeepInfra`, `Parasail`, `StreamLake` | Keep | The ID matches the QwenCloud notice, but the OpenRouter route is served by multiple other providers and no QwenCloud endpoint was returned. Native QwenCloud retirement does not govern those other endpoints. |

`qwen/qwen3.8-2.4t-a95b` is excluded independently by its own OpenRouter
`expiration_date` of 2027-01-19; it is not one of the four model IDs in the
QwenCloud notice.

### Google Gemini Developer API

Several routes are hosted by Google or Google AI Studio, but the endpoint
metadata exposes dated upstream model IDs which are not the same literal IDs
as the unversioned Gemini Developer API lifecycle entries:

| OpenRouter route ID | Endpoint `provider_name` values | Upstream endpoint model ID(s) observed | Decision |
|---|---|---|---|
| `google/gemini-4-argon` | `Google` | `google/gemini-4-argon-20261013` | Keep pending exact lifecycle mapping. Google's Gemini Developer API deprecation table names `gemini-4-argon`; it does not, in the evidence gathered here, explicitly state whether the dated upstream ID is the same retired object. Do not strip the suffix or assume equivalence. |
| `google/gemini-4-argon:batch` | `Google` | `google/gemini-4-argon-20261013:batch` | Same unresolved exact-ID mapping; no OpenRouter expiration was published in the captured list. |
| `google/gemini-3.5-flash` | `Google`, `Google AI Studio` | `google/gemini-3.5-flash-20260519` | Keep pending exact lifecycle mapping. The native API's `gemini-3.5-flash` alias is described as no longer selectable and rerouted, but this endpoint reports a dated snapshot ID. |
| `google/gemini-3.5-flash:batch` | `Google` | `google/gemini-3.5-flash-20260519:batch` | Keep pending exact lifecycle mapping for the same reason. |
| `google/gemini-3.1-flash-lite` | `Google`, `Google AI Studio` | `google/gemini-3.1-flash-lite-20260507` | Keep pending exact lifecycle mapping. The native API lifecycle table marks `gemini-3.1-flash-lite` deprecated with earliest shutdown 2027-05-07, but exact equivalence with the dated endpoint ID is not yet established. |
| `google/gemini-3.1-flash-lite:batch` | `Google` | `google/gemini-3.1-flash-lite-20260507:batch` | Keep pending exact lifecycle mapping for the same reason. |

This distinction is deliberate: AgentBus applies the unversioned Google
Gemini Developer API lifecycle to the direct `/v1beta/models` catalog, where
Google returns its exact API IDs. It does not blindly transfer those entries
to a separately named OpenRouter endpoint variant. These six OpenRouter
routes are not counted as verified deprecation removals; they are explicit
follow-up items until Google's documentation or the serving adapter confirms
the dated IDs' lifecycle. OpenRouter's own non-null `expiration_date` still
filters any such route independently.

### Cohere

The five Cohere namespace routes are all currently hosted by Cohere itself:
`cohere/command-a-plus`, `cohere/command-a`,
`cohere/command-r7b-12-2024`, `cohere/command-r-08-2024`, and
`cohere/command-r-plus-08-2024`. Cohere's [current Command R model page](https://docs.cohere.com/docs/command-r)
still documents the exact `command-r-08-2024` API ID, and the
[September 2025 major deprecation notice](https://docs.cohere.com/v1/changelog/2025-09-15-major-command-deprecations)
deprecates the unversioned `command-r` / `command-r-plus` aliases while naming
the `-08-2024` versions as replacements. It does not deprecate those exact
versioned OpenRouter IDs. The current [Cohere deprecation list](https://docs.cohere.com/docs/deprecations)
also does not list any of these five exact IDs as retired. Therefore no
Cohere route is removed on this evidence. The endpoint response for
`cohere/command-r-08-2024` did report `status=-2`; this is preserved in the
machine-readable endpoint snapshot, but the current documentation reviewed
does not define that OpenRouter status integer as a lifecycle state. It is an
availability/status follow-up, not proof of deprecation.

### NVIDIA NIM

NVIDIA's [current NIM end-of-life notices](https://docs.nvidia.com/nim/large-language-models/resources/eol-notices)
say the listed NIMs remain Active through 2026-12-26, become Deprecated on
2026-12-27, and reach End of Support on 2027-01-17. The notice includes
Nemotron-3-Super-120B, Nemotron-3-Nano-30B, Qwen3.5-397B, Kimi-K2.6, Kimi-K3,
Inkling, Inkling-Small, GLM-5.2, Nemotron-Parse-2.0, DeepSeek-V4-Flash-0731,
DeepSeek-V4.1-Flash, and MiniMax-M3. The lifecycle applies to NVIDIA NIM
deployments; it is not an automatic retirement of those publishers' models on
other hosts.

| Exact OpenRouter route ID | Endpoint `provider_name` values observed | Decision as of 2026-12-24 | Reason |
|---|---|---|---|
| `nvidia/nemotron-3-super-120b-a12b` | `DeepInfra` | Keep | The namespace is NVIDIA but the endpoint is DeepInfra; the NVIDIA NIM notice does not apply to this route host. |
| `nvidia/nemotron-3-nano-omni-30b-a3b-reasoning:free` | `Nvidia` | Keep; exact lifecycle unresolved | This route is actually NVIDIA-hosted, but the notice names `Nemotron-3-Nano-30B`, not the distinct `Nemotron-3-Nano-Omni-30B-A3B-Reasoning` ID. Similar naming is not enough to establish that it is the same NIM deployment. |
| `nvidia/nemotron-3.5-super-vl` | `BaseTen`, `CoreWeave`, `Crusoe`, `Darkbloom`, `DeepInfra`, `Nebius`, `PrimaLabs`, `River`, `Together` | Keep | The notice does not name this exact 3.5 model and its route has no NVIDIA endpoint. |
| `nvidia/nemotron-3.5-lightning` | `CoreWeave`, `Darkbloom`, `DeepInfra`, `Fireworks` | Keep | The notice does not name this exact model and its route has no NVIDIA endpoint. |
| `nvidia/nemotron-3-ultra-550b-a55b` | `BaseTen`, `DeepInfra`, `Fireworks`, `KT` | Keep | Exact route has no NVIDIA endpoint and the NIM notice does not name this Ultra model. |

The free variants of the two 3.5 routes share the same non-NVIDIA hosting
family as their base routes in the inventory; no NIM lifecycle is applied.
Recheck the NIM-hosted Omni route against NVIDIA's exact model card before
making any lifecycle change. The listed NIM models have not reached their
published Deprecated date on the audit date.

Other namespace examples reinforce the same rule: `deepseek/deepseek-v4-flash`
has several third-party endpoint providers, and `moonshotai/kimi-k2.6` is
offered through providers other than Moonshot. Their native publisher lifecycle
must not be copied to those OpenRouter routes.

## Relationship to the 22 OpenRouter expirations

This host-specific rule is separate from the 22 routes in
`openrouter-tool-models-live-2026-12-24.json` whose OpenRouter-owned
`expiration_date` is non-null. Those 22 remain excluded by the route expiry
filter regardless of endpoint host. The three Mistral-only routes above are
additional exclusions among the routes whose OpenRouter `expiration_date` is
null. `mistralai/codestral-2508` and its `:batch` variant remain excluded by
their OpenRouter expiration date (2026-12-31); that decision does not depend on
the Mistral host check.

## Implementation and regression coverage

- `models.OpenRouter` filters non-null OpenRouter `expiration_date` values
  first, then checks the four exact Mistral lifecycle candidates.
- `openRouterMistralDeprecated` requests the route's `/endpoints` resource,
  passes the same API key when one is available, and only excludes when every
  returned endpoint is Mistral.
- `TestOpenRouterAppliesMistralLifecycleOnlyToMistralOnlyRoutes` covers the
  three excluded routes, the Mistral + Bedrock multi-host route, and a
  non-Mistral-hosted route.
- `TestOpenRouterRetainsMistralCandidateWhenEndpointHostCannotBeVerified`
  covers the fail-open behavior after an endpoint lookup error.

These are point-in-time host observations. Re-check the endpoint API when the
model list is refreshed; do not turn this table into a permanent static
provider mapping.
