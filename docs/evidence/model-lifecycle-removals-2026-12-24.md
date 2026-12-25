# Model lifecycle evidence and cleanup — 2026-12-24

This is a point-in-time record of the model IDs and catalog behavior changed
for the AgentBus coding-agent picker. Lifecycle is provider-specific. The
same old-looking ID can be retired on one API and still be a routable alias on
another provider's platform; those are different access paths.

## Google Gemini Developer API

Source: [Google AI Studio — Gemini deprecations](https://ai.google.dev/gemini-api/docs/deprecations), checked 2026-12-24.

| Exact ID | Google's published date/status | AgentBus catalog treatment |
| --- | --- | --- |
| `gemini-4-argon` | Shutdown December 15, 2026. Existing projects are transparently routed to `gemini-4-carbon`; new projects cannot call Argon. | Excluded from the canonical direct Gemini API catalog after the date. It is not rewritten to Carbon in the picker. |
| `gemini-3.7-flash` | Deprecated and no longer selectable in Google AI Studio; API endpoint is not shut down and routes to `gemini-3.8-flash`. | Excluded as a deprecated alias even without a shutdown date. A picker entry named `gemini-3.7-flash` would not identify the model actually serving the call. |
| `gemini-3.5-flash` | Deprecated and no longer selectable in Google AI Studio; the endpoint automatically routes API requests to `gemini-3.6-flash`. | Excluded as a deprecated alias even without a shutdown date. This is not a version-age heuristic. |
| `gemini-3-pro-preview` | Shutdown March 9, 2026. | Excluded. |
| `gemini-3.1-flash-lite-preview` | Shutdown May 25, 2026. | Excluded. |
| `gemini-3.1-flash-lite` | Deprecation table lists an earliest shutdown date of May 7, 2027. Google defines the date as the earliest possible shutdown, and deprecation is the prior announcement that support ends. | Excluded from new direct-Gemini API choices now because Google has announced deprecation; this does not claim that requests have already stopped working. |
| `gemini-2.5-pro` | Shutdown December 1, 2026; requests are rerouted to `gemini-3.8-flash`. | Excluded. |
| `gemini-2.5-computer-use-preview-10-2025` | Shutdown July 28, 2026. | Excluded. |
| `gemini-2.5-pro-preview-03-25` | Shutdown December 2, 2025. | Excluded. |
| `gemini-2.5-pro-preview-05-06` | Shutdown December 2, 2025. | Excluded. |
| `gemini-2.5-pro-preview-06-05` | Shutdown December 2, 2025. | Excluded. |
| `gemini-2.5-flash` | Shutdown December 1, 2026; requests are rerouted to `gemini-3.5-flash-lite`. | Excluded. |
| `gemini-2.5-flash-preview-05-20` | Shutdown November 18, 2025. | Excluded. |
| `gemini-2.5-flash-preview-09-2025` | Shutdown February 17, 2026. | Excluded. |
| `gemini-2.5-flash-lite-preview-09-2025` | Shutdown March 31, 2026. | Excluded. |
| `gemini-2.0-flash` | Shutdown June 1, 2026. | Excluded. |
| `gemini-2.0-flash-001` | Shutdown June 1, 2026. | Excluded. |
| `gemini-2.0-flash-lite` | Shutdown June 1, 2026. | Excluded. |
| `gemini-2.0-flash-lite-001` | Shutdown June 1, 2026. | Excluded. |
| `gemini-2.0-flash-lite-preview` | Shutdown December 9, 2025. | Excluded. |
| `gemini-2.0-flash-lite-preview-02-05` | Shutdown December 9, 2025. | Excluded. |

Important exceptions, also verified against the same page:

* `gemini-2.5-flash-lite` is **not deprecated** and has no shutdown date. Google
  says it remains available to accounts that had prior Gemini 2.5 usage. It is
  deliberately not in the removal list.
* `gemini-3.1-pro-preview` and `gemini-3-flash-preview` have no shutdown date
  announced on the current deprecations page. They are not removed just because
  they are previews.
* **Correction from the current Google deprecations page checked 2026-12-24:**
  `gemini-2.5-flash-preview-tts`, `gemini-2.5-pro-preview-tts`, and
  `gemini-3.1-flash-tts-preview` each have an earliest shutdown date of
  **January 30, 2027**. The previous December 18, 2026 dates recorded in the
  earlier audit draft were stale and are superseded by the current primary
  source. All three are already deprecated (the shutdown date is not the
  announcement date) and are excluded from new-agent selection in the direct
  Gemini Developer API catalog. The current replacement TTS models are
  `gemini-3.8-flash-tts` and `gemini-3.8-flash-lite-tts`.

Google's page defines deprecation as the announcement that support is no
longer provided and shutdown will follow. The date column is the *earliest
possible shutdown date*, not the date on which deprecation first begins. Thus a
future date still means the model is already deprecated for new selection.

Scope note: the current Antigravity harness does not consume Google's broad
Gemini Developer API catalog. Its subscription and Gemini API-key modes both
query `agy models`, because Antigravity accepts only IDs its own CLI knows.
The Google lifecycle table above is isolated to the generic direct-Gemini
catalog helper; it must not be applied to Antigravity or Vertex AI.

## Anthropic

Source: [Anthropic Models API](https://platform.claude.com/docs/en/api/models/list),
[Anthropic model deprecations](https://platform.claude.com/docs/en/about-claude/model-deprecations),
and [Claude Code model configuration](https://code.claude.com/docs/en/model-config), checked 2026-12-24.

Anthropic's API explicitly reports `active`, `deprecated`, or `retired`.
`deprecated` models can remain callable by existing organizations but are
closed to new adopters; `retired` models fail. The AgentBus direct Anthropic
catalog now requests `lifecycle[]=active`, rather than the default response
which includes both active and deprecated. This removes all deprecated and
retired records without hardcoding a list of model versions.

Claude Code subscription aliases are a different interface. The UI shows the
CLI aliases literally (`opus`, `fable`, `sonnet`, `haiku`) and also accepts a
full version ID when entered. Alias resolution belongs to the installed CLI
and signed-in account; Anthropic API lifecycle filtering does not govern them.

## OpenAI

Source: [OpenAI Models API](https://developers.openai.com/api/reference/resources/models/methods/list), checked 2026-12-24.

OpenAI's authenticated model response provides `shutdown_date`, with null
meaning no deprecation/shutdown has been announced. OpenAI explicitly defines
the model as Deprecated before the later shutdown date, even while existing
calls remain usable. AgentBus paginates the organization catalog using
OpenAI's `after`/`last_id`/`has_more` contract and excludes every record with
any non-null `shutdown_date`. This rule is exclusive to OpenAI.

## OpenRouter, Mistral, DeepSeek and the other routed namespaces

Source: [OpenRouter Models API](https://openrouter.ai/docs/api_reference/models),
captured from `GET /api/v1/models?supported_parameters=tools` on 2026-12-24.

The capture contains 398 exact `provider/model` IDs across 43 author
namespaces. With an OpenRouter key, AgentBus uses `/api/v1/models/user`, which
reflects that key's workspace guardrails, provider preferences and privacy
settings; without a key, it uses the public list. The six previously checked-in
starter IDs were all still present in this capture. They were removed from the
registry because a curated snapshot is not an authoritative default—not
because they were falsely declared retired.

OpenRouter's `expiration_date` is its endpoint-specific deprecation date. The
live capture has 22 records with a non-null date. Those exact route IDs are
excluded now, even if the date is in the future. That 22-route rule is always
applied first.

A publisher's own lifecycle table does not automatically govern an OpenRouter
route. The route's actual endpoint-host response must be inspected before a
publisher lifecycle can apply. For example,
`deepseek/deepseek-v4-flash` is currently offered through Azure, Baidu, Cohere,
DeepInfra, Parasail, SiliconFlow, and StreamLake; `moonshotai/kimi-k2.6` is
offered through multiple providers in addition to Moonshot AI; and
`mistralai/mistral-nemo` is served by non-Mistral endpoints. Those routes are
not removed by a publisher-name heuristic.

There are three additional Mistral lifecycle exclusions beyond the 22
OpenRouter-expiry records: `mistralai/mistral-medium-3-5`,
`mistralai/mistral-medium-3-5:batch`, and
`mistralai/mistral-large-2512:batch`. Mistral announced native API deprecation
for `mistral-medium-3-5` and `mistral-large-2512` on 2026-10-31, with retirement
scheduled for 2027-04-30. OpenRouter's per-route endpoint API showed that each
of those three routes had only Mistral endpoints on 2026-12-24, so that native
deprecation applies to the endpoint actually serving them. The normal
`mistralai/mistral-large-2512` route remains selectable because its endpoint
response also included Amazon Bedrock, whose Mistral Large 3 deployment is
Active. If endpoint lookup fails or produces no endpoints, AgentBus retains
the route rather than guessing. See
[`openrouter-endpoint-host-audit-2026-12-24.md`](openrouter-endpoint-host-audit-2026-12-24.md)
for exact endpoint names, method, and regression tests.

The 22 OpenRouter-expiry IDs remain preserved as historical evidence. The
three additional host-verified Mistral exclusions are not `expiration_date`
rows; they are a separate dynamic publisher-lifecycle check. Thus the current
selection decision is 22 route-expiry exclusions plus up to 3 additional
Mistral-only-host exclusions (the latter are fail-open if host identity cannot
be verified). The complete exact-ID capture and metadata are preserved in
[`openrouter-tool-models-2026-12-24.json`](openrouter-tool-models-2026-12-24.json)
and the readable index in
[`openrouter-tool-models-2026-12-24.md`](openrouter-tool-models-2026-12-24.md).

## Antigravity / Google CLI

Source: [Google Antigravity — Choose a model](https://antigravity.google/docs/models/),
checked 2026-12-24.

The four hardcoded first-probe entries for
`gemini-4-hydrogen-low/medium/high/xhigh` were removed. They were a static
fallback, not an official retirement record. The current documentation still
describes Hydrogen alongside Neon, Carbon and Helium. Effort is encoded in the
exact CLI slug (`xhigh`, for example); the actual per-account/per-machine list
comes from `agy models`. This prevents AgentBus from showing a model that the
current runner's own CLI/account does not offer.
