# Provider-by-provider model catalog and lifecycle audit — 2026-12-24

This is the publisher audit ledger for **all 43 namespaces** in the live
OpenRouter tool-capable catalog. It is not yet a completed per-model lifecycle
sign-off for all 398 IDs: rows below explicitly identify exact-ID and lifecycle
gaps that remain unresolved. The exact inventory (every exact
`provider/model` ID, display name, context and route expiry) is in
[`openrouter-tool-models-live-2026-12-24.md`](openrouter-tool-models-live-2026-12-24.md)
and its machine-readable source
[`openrouter-tool-models-live-2026-12-24.json`](openrouter-tool-models-live-2026-12-24.json).
The exact endpoint provider names, upstream endpoint IDs, status values and
lookup outcomes for all 398 routes are tabulated in
[`openrouter-route-host-matrix-2026-12-24.md`](openrouter-route-host-matrix-2026-12-24.md)
and retained in the raw JSON endpoint capture.
The 398 routes are not a substitute for checking their owners' own docs.

## Rules used in this ledger

1. **OpenRouter route availability:** its own `expiration_date` is the
   deprecation date for that exact endpoint. A non-null value means the route
   is already deprecated for new selection, including when the date is in the
   future. The app excludes it. `null` means OpenRouter has not announced an
   expiry for that route. This is the rule for the OpenRouter access path only.
2. **Publisher lifecycle:** separately record the publisher's native API/CLI
   rule. Never copy that state onto an OpenRouter route merely because the
   namespace has the publisher's name. OpenRouter may route that model through
   Bedrock, Azure, Fireworks, DeepInfra or another host with a different
   lifecycle.
3. **Hosting-provider lifecycle:** where endpoint metadata proves that every
   host for a route is the publisher/serving platform, the exact upstream model
   ID must also match the lifecycle notice before its lifecycle can apply.
   A namespace prefix or a similar-looking version is not enough. If the
   endpoint list contains another active host, or the exact upstream ID cannot
   be reconciled, do not remove the route on that native notice alone.
4. **No guessed retirements:** a release date, model number, preview suffix or
   old-looking name is not itself evidence of deprecation. Unknown evidence is
   marked unresolved below, not silently treated as active or retired.
5. The live route capture is a point-in-time inventory, not a permanent
   fallback. The application fetches the live list and requests tool-capable
   routes. It always filters OpenRouter's non-null `expiration_date`, and it
   has narrowly scoped host-verified Mistral lifecycle filtering for three
   additional routes; see the endpoint-host evidence below.

6. The full endpoint-host API was queried for all 398 snapshot IDs: 395
   returned data, 3 returned HTTP 404, and 92 distinct serving-provider names
   were observed. The raw response is preserved in
   [`openrouter-endpoint-hosts-live-2026-12-24.json`](openrouter-endpoint-hosts-live-2026-12-24.json).

## All 43 publisher namespaces

The inventory column links to the exact namespace section in the complete
live capture. “Publisher check” describes the owning company's independent
model docs. “Route decision” is always made from OpenRouter's own endpoint
metadata, not from a publisher-name heuristic.

| Namespace | Exact inventory | Official publisher/serving catalog method and lifecycle source | Audit state / specific distinction |
|---|---|---|---|
| `aion-labs` | [5 IDs](openrouter-tool-models-live-2026-12-24.md#aion-labs-5) | Aion's public OpenAI-compatible `GET https://api.aionlabs.ai/v1/models`; its docs say model discovery is public and list the current IDs. [API reference](https://api.aionlabs.ai/docs/api-reference/), [model catalog](https://api.aionlabs.ai/docs/models/). | Catalog method verified. No separate lifecycle state field or deprecation schedule was found in the current model docs; exact current API list is the publisher authority. Do not infer retirement by release age. |
| `amazon` | [7 IDs](openrouter-tool-models-live-2026-12-24.md#amazon-7) | For Amazon Bedrock-hosted models, `ListFoundationModels` / `GetFoundationModel` returns `modelLifecycle`; model cards and region-specific availability define lifecycle. [Bedrock lifecycle](https://docs.aws.amazon.com/bedrock/latest/userguide/model-lifecycle.html). | Lifecycle method verified: `Active`, `Legacy`, `End-of-Life`. Legacy is already restricted for new customers; EOL is no longer usable. The status belongs to the Bedrock model/region, not an Amazon publisher-name string or another provider's endpoint. |
| `anthropic` | [38 IDs](openrouter-tool-models-live-2026-12-24.md#anthropic-38) | Direct Anthropic API: paginated `GET /v1/models`, request `lifecycle[]=active`, retain only `lifecycle=active`. [Models API](https://platform.claude.com/docs/en/api/models/list), [deprecations](https://platform.claude.com/docs/en/about-claude/model-deprecations). | Lifecycle verified: `active`, `deprecated`, `retired`. AgentBus direct Anthropic adapter applies active-only. **Do not apply that filter to OpenRouter routes**; use OpenRouter expiry for those. |
| `baidu` | [2 IDs](openrouter-tool-models-live-2026-12-24.md#baidu-2) | Baidu Qianfan's [Model List](https://intl.cloud.baidu.com/en/doc/qianfan/s/7m95lyy43-intl-en) (updated 2026-12-03) lists endpoint IDs, context and rate limits; its version-upgrade/retirement mechanism is documented separately. | Catalog source found. Qianfan has its own retirement process and version IDs; this is not the same as OpenRouter route expiry. Exact historical retirement rows need to be matched against the two live namespace IDs before any publisher-specific decision. |
| `bytedance-seed` | [3 IDs](openrouter-tool-models-live-2026-12-24.md#bytedance-seed-3) | ByteDance Seed's official [Seed2 model page](https://seed.bytedance.com/en/seed2) and official platform model catalog. | Current family docs found (Seed2 Pro/Lite/Mini and current releases). No authoritative per-ID lifecycle field/deprecation schedule for the OpenRouter subset was confirmed in this pass. Keep route availability tied to OpenRouter expiry until exact ID mapping is verified. |
| `cohere` | [5 IDs](openrouter-tool-models-live-2026-12-24.md#cohere-5) | Direct Cohere API paginated `GET /v1/models` returns `is_deprecated`, supported endpoints and `next_page_token`; `GET /v1/models/:model` gives per-model details. [List Models](https://docs.cohere.com/reference/list-models), [Get a Model](https://docs.cohere.com/reference/get-model), [deprecation history](https://docs.cohere.com/docs/deprecations). | All five current OpenRouter routes are Cohere-hosted. The exact IDs `command-a-plus`, `command-a`, `command-r7b-12-2024`, `command-r-08-2024`, and `command-r-plus-08-2024` are still documented by Cohere; the 2025 deprecation notice names the unversioned `command-r`/`command-r-plus` aliases and explicitly recommends the `-08-2024` snapshots as replacements. No exact route ID in this five-model set is listed as retired. `command-r-08-2024` returned OpenRouter endpoint `status=-2`; Cohere's docs do not define that OpenRouter integer as a lifecycle state, so availability needs separate status-code interpretation. See endpoint-host audit. |
| `deepseek` | [21 IDs](openrouter-tool-models-live-2026-12-24.md#deepseek-21) | DeepSeek's own model listing and [API updates](https://api-docs.deepseek.com/updates/). | Current DeepSeek docs identify V4.1 Flash as the successor and mark V4 Flash / V4 Flash Vision Exp as retired compatibility aliases. This applies to direct DeepSeek API IDs. It is **not** copied onto an OpenRouter route, which may have other upstream endpoints. Exact route decisions still use OpenRouter expiry. |
| `elorian` | [1 ID](openrouter-tool-models-live-2026-12-24.md#elorian-1) | Elorian's official [Glimpse release](https://elorian.ai/blog/introducing-glimpse) (2026-10-16) and [models page](https://elorian.ai/models) identify Glimpse as its visual-thinking model and state that it is available through Elorian's API/platform. | Exact `elorian/glimpse` publisher/model match is supported. Glimpse is a research preview, not described as retired. No public lifecycle field, shutdown schedule, or complete model-list contract was found; therefore do not infer deprecation. OpenRouter expiry remains the route gate. |
| `fireworks` | [1 ID](openrouter-tool-models-live-2026-12-24.md#fireworks-1) | Fireworks [Ember-1 model page](https://fireworks.ai/models/fireworks/ember-1) exposes exact path `accounts/fireworks/models/ember-1`, state `Ready`, serverless availability and function calling. Fireworks also documents account model-list APIs: `GET /v1/accounts/fireworks/models` and `GET /v1/accounts/{account_id}/models`. | Exact native `fireworks/ember-1` match is present and marked Ready in the Fireworks model page checked during this pass. This does not override the OpenRouter route's `2027-01-19` expiry: the OpenRouter endpoint is excluded from new AgentBus assignments, while native Fireworks availability is a separate surface. |
| `google` | [43 IDs](openrouter-tool-models-live-2026-12-24.md#google-43) | Gemini Developer API `models.list` plus Google's per-ID [deprecation schedule](https://ai.google.dev/gemini-api/docs/deprecations). | Direct Gemini Developer API mapping is implemented by exact unversioned API ID. Antigravity `agy models`, Vertex AI and OpenRouter are separate sources/surfaces. The endpoint-host capture shows Google-hosted OpenRouter routes whose upstream endpoint names are dated variants (for example `gemini-4-argon-20261013`, `gemini-3.5-flash-20260519`, `gemini-3.1-flash-lite-20260507`). The current deprecation table names the unversioned IDs; exact equivalence with these dated upstream IDs has not been established, so these routes are explicitly unresolved and are not excluded by a guessed suffix-stripping rule. OpenRouter's own non-null expiry still applies. |
| `ibm-granite` | [1 ID](openrouter-tool-models-live-2026-12-24.md#ibm-granite-1) | IBM's [Granite 4.2 documentation](https://www.ibm.com/granite/docs/models/granite/) and [model selector](https://www.ibm.com/granite/playground/model-selector/models) identify Granite 4.2 8B as a current 8B model with tool-calling and agentic-workflow capabilities; IBM's [Granite 4.2 release article](https://research.ibm.com/blog/introducing-granite-4-2) confirms the family release. | Exact `ibm-granite/granite-4.2-8b` family/version/size match is supported. IBM's older docs page warns it is no longer updated; prefer the current model selector and model repositories. No exact-ID retirement date or lifecycle API was found, so do not infer deprecation. |
| `inclusionai` | [4 IDs](openrouter-tool-models-live-2026-12-24.md#inclusionai-4) | InclusionAI's Ling family model cards, official releases and model-specific documentation. | Current family/release source located. One exact OpenRouter route has an OpenRouter expiry: `inclusionai/lingsante-3.1-air-vl` (2027-01-10). Do not treat this as an InclusionAI-wide retirement. Verify each remaining ID against its individual model card. |
| `kt` | [1 ID](openrouter-tool-models-live-2026-12-24.md#kt-1) | KT's official [Token Factory Mi:dm K 3.0 Pro model page](https://tokenfactory.kt.com/models/kt/midm-k-3.0-pro) and the [Mi:dm K 3.0 Pro technical paper](https://arxiv.org/abs/2612.37199). | Exact `kt/midm-k-3.0-pro` ID and model identity match the KT-hosted OpenRouter endpoint. The official page identifies the current 120B/12B-active MoE model; no exact retirement/deprecation notice was found. |
| `liquid` | [3 IDs](openrouter-tool-models-live-2026-12-24.md#liquid-3) | Liquid AI's [complete LFM model library](https://docs.liquid.ai/lfm/models/complete-library) provides model-specific formats and runtime support. | Catalog and version family verified. The library includes LFM3, LFM2.5 and specialist models; no general retired/deprecated lifecycle API was identified. A model absent from the current local-runtime matrix is not automatically retired. Match exact model card and OpenRouter expiry. |
| `meta` | [10 IDs](openrouter-tool-models-live-2026-12-24.md#meta-10) | Meta Model API's [Models catalog](https://dev.meta.ai/docs/models), per-family pages and hosted model versions. | Model lines and exact versions verified: Muse Wonder, Spark, Ember, Image, Video, Voice and SAM, etc. Muse Spark 1.3 is current; Spark 1.1/1.2 remain documented versions. A version being previous is not enough to remove it absent an availability/lifecycle signal. Hosted API and open-weight Muse Glimmer/Spark Open are separate. |
| `meta-llama` | [5 IDs](openrouter-tool-models-live-2026-12-24.md#meta-llama-5) | Meta's Llama model release pages, official model cards and Hugging Face organization. | Open-weight family; there is no single Meta-hosted API model-list/lifecycle endpoint covering all downstream hosts. Use each exact Llama model card/license/support state for publisher status; OpenRouter expiry governs the route. Do not treat an older Llama weight as retired merely due to a newer release. |
| `minimax` | [6 IDs](openrouter-tool-models-live-2026-12-24.md#minimax-6) | MiniMax's official [model invocation/supported models](https://platform.minimax.io/docs/guides/text-generation) and API overview/model comparison. | Current official list includes M4/M4-Highspeed, M3.1-Flash, M3, and the separately identified third-party DeepSeek-Flash. Older API model states must be matched with MiniMax's API-specific lifecycle, not the M Plan/Code subscription model names. OpenRouter route expiry remains separate. |
| `mistralai` | [19 IDs](openrouter-tool-models-live-2026-12-24.md#mistralai-19) | Mistral's [model lifecycle overview](https://docs.mistral.ai/getting-started/models/models_overview/) and [deprecated/retired model table](https://docs.mistral.ai/models/). | The exact native API IDs `mistral-large-2512` and `mistral-medium-3-5` were deprecated Oct31 2026, with retirement Apr30 2027. OpenRouter endpoint-host checks on 2026-12-24 show `mistral-medium-3-5`, `mistral-medium-3-5:batch`, and `mistral-large-2512:batch` are hosted only by Mistral; AgentBus excludes those three from new OpenRouter selection. `mistral-large-2512` has both Mistral and Amazon Bedrock endpoints, so it remains selectable through the still-Active Bedrock endpoint. `mistral-large-2512` status does not override `codestral-2508`/batch OpenRouter expiry on Dec31. Third-party-hosted Mistral-Namespace routes remain governed by their actual endpoints + OpenRouter expiry. See [per-route endpoint-host evidence](openrouter-endpoint-host-audit-2026-12-24.md). |
| `moonshotai` | [9 IDs](openrouter-tool-models-live-2026-12-24.md#moonshotai-9) | Moonshot/Kimi official [model catalog](https://platform.moonshot.ai/docs/models) and account API model list. | Model-specific new-user/registration and sunset rules apply to direct Moonshot API. `moonshotai/kimi-k2.5` has OpenRouter route expiry Jan26 2027. That route date, not the native API policy, controls OpenRouter selection. Each K2/K3 model requires exact matching before removal. |
| `motif-technologies` | [1 ID](openrouter-tool-models-live-2026-12-24.md#motif-technologies-1) | Motif's [official model catalog](https://motiftech.io/en/resources/models/) and [release notes](https://chat.motiftech.io/release). | Motif 3 is the current agentic model; official release history includes launch and updates. No public API model-list/lifecycle field was found. Verify the exact OpenRouter model against the Motif model page; route expiry is the availability gate. |
| `nex-agi` | [1 ID](openrouter-tool-models-live-2026-12-24.md#nex-agi-1) | Nex-AGI official Nex-N2.5/N2.6 and GitHub model card repositories. | Official family and model cards are found; hosted OpenRouter access is named per release. No single official list/deprecation API was found. Exact model version and release state must be matched before native lifecycle claims. Route expiry is authoritative for OpenRouter. |
| `nvidia` | [8 IDs](openrouter-tool-models-live-2026-12-24.md#nvidia-8) | NVIDIA NIM [end-of-life notices](https://docs.nvidia.com/nim/large-language-models/resources/eol-notices) and per-model NIM cards. | NIM defines `Active`, `Deprecated`, and `End of Support`. Its current notice says listed models remain fully supported/Active until **2026-12-27**, become Deprecated then, and reach End of Support **2027-01-17**. As of the audit date (Dec24), that status has not yet changed to Deprecated. Exact OpenRouter endpoint-host checks: `nvidia/nemotron-3-super-120b-a12b` is DeepInfra-only; the three `nemotron-3.5-*` routes are hosted by non-NVIDIA providers; `nvidia/nemotron-3-ultra-550b-a55b` is hosted by BaseTen, DeepInfra, Fireworks and KT. Only `nvidia/nemotron-3-nano-omni-30b-a3b-reasoning:free` reports NVIDIA as a host, but NVIDIA's notice names the distinct `Nemotron-3-Nano-30B`, not this exact Omni variant. Do not transfer that notice without an exact model-card/lifecycle match. No NVIDIA route is excluded by this notice today; re-audit after Dec27. See the endpoint-host notes below. |
| `openai` | [91 IDs](openrouter-tool-models-live-2026-12-24.md#openai-91) | Direct OpenAI API `GET /v1/models` per organization and OpenAI [deprecation/shutdown policy](https://developers.openai.com/api/docs/deprecations). | Non-null `shutdown_date` means OpenAI has announced Deprecated status, even if existing requests still work until shutdown. AgentBus removes those direct API IDs for new selections. Codex account catalog and OpenRouter exact route expiry are separate. |
| `particle-ai` | [2 IDs](openrouter-tool-models-live-2026-12-24.md#particle-ai-2) | Particle's [official developer/API site](https://particle.ai/) and its model-specific docs/pricing. | Current docs advertise Particle-1 and selected hosted models (DeepSeek V4.1 Flash, GLM 5.3 Flash, Kimi K3.1 Pro). No public lifecycle field/list endpoint was confirmed. The exact publisher route and serving-provider identity need to be matched; do not assume a model authored by another company shares Particle's lifecycle. |
| `perceptron` | [1 ID](openrouter-tool-models-live-2026-12-24.md#perceptron-1) | Perceptron's [Mk1.5 release](https://www.perceptron.inc/blog/introducing-perceptron-mk1-5), [developer docs](https://docs.perceptron.inc/) and SDK release history. | Exact current API ID is `perceptron-mk1.5`; `perceptron-mk1.5-preview` was renamed and raises `model_renamed` per SDK 0.4.0. This is a rename, not a blanket removal of the current Mk1.5. Verify exact route ID. |
| `prime-intellect` | [2 IDs](openrouter-tool-models-live-2026-12-24.md#prime-intellect-2) | Prime Inference [overview](https://docs.primeintellect.ai/inference/overview), shared catalog and `prime inference models`. | Shared hosted/gateway model IDs differ from dedicated endpoint `servedModelAlias`; the deployment lifecycle is separate. Gateway routes may be served by an external provider. Exact catalog/serving type matters; publisher-native model lifecycle does not automatically control a gateway route. |
| `prism-ml` | [2 IDs](openrouter-tool-models-live-2026-12-24.md#prism-ml-2) | PrismML's official [Bonsai 2 27B release](https://prismml.com/news/bonsai-2-27b), [Bonsai 2 family release](https://prismml.com/news/bonsai-2-family), and [Bonsai documentation](https://docs.prismml.com/get-started/introduction) identify Ternary Bonsai 2 9B and 27B as official model variants. | Exact 9B and 27B route names match PrismML's own Bonsai 2 lineup; the prior publisher-identity uncertainty is resolved by official release/model documentation. The docs show the family is current but provide no complete retirement API or date schedule; do not infer deprecation from a newer 27B/2.5 release. |
| `qwen` | [46 IDs](openrouter-tool-models-live-2026-12-24.md#qwen-46) | QwenCloud's [model catalog](https://docs.qwencloud.com/), [model deprecation policy](https://docs.qwencloud.com/changelog/model-deprecation), and [selected legacy Qwen3.5 retirement notice](https://docs.qwencloud.com/changelog/model-deprecations/qwen3.5-legacy-models). | QwenCloud distinguishes retirement announcement (new users lose access), End of Marketing (**2026-11-18** for the four named models), and End of Service (**2027-01-19 10:00 UTC+8**). The notice names `qwen3.5-plus`, `qwen3.5-plus-2026-02-15`, `qwen3.5-plus-2026-04-20`, and `qwen3.5-397b-a17b`. Endpoint checks on 2026-12-24 show OpenRouter `qwen/qwen3.5-plus-20260420` and `qwen/qwen3.5-plus-02-15` are Alibaba-hosted, while `qwen/qwen3.5-397b-a17b` is multi-hosted (Alibaba, DeepInfra, Parasail, StreamLake); none reports QwenCloud as the serving endpoint. The dated `plus` slug also differs from the literal ID in the notice. Therefore do not apply the QwenCloud account/pool retirement to these OpenRouter routes; retain them under OpenRouter's own route expiry. `qwen/qwen3.8-2.4t-a95b` remains excluded for its own OpenRouter `expiration_date` (2027-01-19), independently of QwenCloud. |
| `radixark` | [1 ID](openrouter-tool-models-live-2026-12-24.md#radixark-1) | The publisher's [RadixArk/DaisyRose-27B model card](https://huggingface.co/RadixArk/DaisyRose-27B) identifies DaisyRose-27B as RadixArk's first multimodal reasoning model and describes its Qwen3.8-27B base, image understanding and 256K context. | Exact `radixark/daisyrose-27b` match is verified against the publisher's model card. The card is a release/model description, not a hosted API lifecycle policy; no deprecation or retirement notice was found. Do not infer retirement. |
| `recursive` | [1 ID](openrouter-tool-models-live-2026-12-24.md#recursive-1) | Recursive's [Flint release](https://recursive.com/updates/introducing-recursive-flint) and exact [Flint 1.1 model card](https://huggingface.co/RecursiveSI/flint-v1.1). | Recursive Flint 1.1 supersedes the earlier Flint checkpoint; local/open-weight checkpoints have no shared hosted API lifecycle. The exact OpenRouter ID must be matched to the current checkpoint. A newer checkpoint alone does not prove the older route is retired. |
| `reflection` | [1 ID](openrouter-tool-models-live-2026-12-24.md#reflection-1) | The publisher's [Reflection/Beam-1.0-501B-A23B model card](https://huggingface.co/reflection/Beam-1.0-501B-A23B) identifies Beam 1.0 501B A23B, its 501B/23B MoE architecture, 1M context and agentic tool-use capabilities. | Exact `reflection/beam-1.0-501b-a23b` match is verified against Reflection's model card. No native hosted API retirement date or general lifecycle API was found; do not infer that an earlier Reflection 70B release controls this model's status. |
| `rekaai` | [1 ID](openrouter-tool-models-live-2026-12-24.md#rekaai-1) | Reka's `GET https://api.reka.ai/v1/models` is authoritative per API key. [Models](https://docs.reka.ai/chat/models). | Reka states the model list changes as models are added and retired, and accounts may see more than the public docs; catalog is the live key-specific authority. It includes Reka models and curated third-party models served on Reka infrastructure. |
| `relace` | [1 ID](openrouter-tool-models-live-2026-12-24.md#relace-1) | Relace's [official API documentation](https://docs.relace.ai/docs/introduction) and model-specific guides. | Current product docs describe Compact, Fast Agentic Search and Instant Apply. A complete exact model-list/lifecycle endpoint and the route's host have not yet been verified. Do not assume every Relace namespace ID is an LLM generation model. |
| `sakana` | [4 IDs](openrouter-tool-models-live-2026-12-24.md#sakana-4) | Sakana's [current Models API/catalog](https://console.sakana.ai/models), [Get Started/API guide](https://console.sakana.ai/get-started), and [Sakana Namazu model page](https://console.sakana.ai/models?model=sakana-namazu). | Exact current API IDs are confirmed for `sakana/fugu-max`, `sakana/fugu-ultra`, and `sakana/sakana-namazu` (the latter is the documented alias for `sakana-namazu-v1.0`). Sakana documents `fugu-ultra-v2.0`, but the OpenRouter route `sakana/fugu-ultra-v2` is not a literal match; keep that one unresolved rather than stripping `.0`. The live API catalog is the lifecycle authority; no retirement notice applies to the three exact current IDs. |
| `scaledown` | [2 IDs](openrouter-tool-models-live-2026-12-24.md#scaledown-2) | ScaleDown [API documentation](https://docs.scaledown.ai/introduction) and task-specific CDM docs. | ScaleDown exposes constrained-decoding task models (Classify, Extract, Toolcall, Summarize, Compress), not a conventional general LLM family. Verify model/endpoint compatibility rather than classifying it as chat just because it appears in an OpenRouter namespace. |
| `stepfun` | [2 IDs](openrouter-tool-models-live-2026-12-24.md#stepfun-2) | StepFun's official [Step 3.7 Flash platform guide](https://platform.stepfun.ai/docs/en/guides/models/step-3.7-flash), [Step 5 platform guide](https://platform.stepfun.com/docs/zh/guides/models/step-5), and [Step 5 release page](https://www.stepfun.com/step-5/). | Both exact route IDs are verified current: `stepfun/step-3.7-flash` and `stepfun/step-5`. The official Step 5 guide explicitly gives model ID `step-5`, 1M context and multimodal/tool-capable agent workflows. The endpoint-host matrix shows Step 5 has both StepFun and Together endpoints; native StepFun lifecycle is not transferred to Together. No retirement notice was found for either exact model. |
| `subquadratic` | [1 ID](openrouter-tool-models-live-2026-12-24.md#subquadratic-1) | SubQ's API-key-scoped [Models API](https://docs.subq.ai/using-the-api/models/). | Exact IDs are case-sensitive, versioned IDs coexist with `-latest` aliases, and the API returns the models the key can use. Savant 1.4/1.5 status is Preview/Early access; a newer version does not imply the old version is retired. Account model list is the selection authority. |
| `tencent` | [3 IDs](openrouter-tool-models-live-2026-12-24.md#tencent-3) | Tencent's official [Hy model catalog](https://hunyuan.tencent.com/model/hy-model) and [model update log](https://hunyuan.tencent.com/model/hy-model/update-log) list Hy4.1 Flash (updated 2026-12-24) and Hy4 (updated 2026-11-04), with tool calling and agent capabilities documented for Hy4.1 Flash. | `tencent/hy4.1-flash` and `tencent/hy4` match current official catalog entries. The exact `tencent/hy4-flash` variant needs a direct matching catalog entry or API response. The update log is not a retirement policy; no retirement dates should be inferred. |
| `thinkingmachines` | [7 IDs](openrouter-tool-models-live-2026-12-24.md#thinkingmachines-7) | Thinking Machines' exact model cards/releases and, if served by NIM, NVIDIA NIM lifecycle. | `thinkingmachines/inkling-small` has OpenRouter expiry Dec24 2026 and is therefore excluded by OpenRouter today. NIM's separate Inkling/Inkling Small state remains Active until Dec27 under its own EOL notice. The two route surfaces must not be conflated. |
| `upstage` | [3 IDs](openrouter-tool-models-live-2026-12-24.md#upstage-3) | Upstage's [complete model/version history](https://console.upstage.ai/docs/models/history), [API model aliases](https://console.upstage.ai/docs/capabilities/generate/chat), and [Responses API model enum](https://console.upstage.ai/api/responses). | All three exact route IDs are current: `upstage/solar-mini-4-5` is the current Solar Mini 4.5 alias; `upstage/solar-pro-4-contributor` is the current contributor alias for Solar Pro 4; and legacy `upstage/solar-pro4` is explicitly documented as a previous alias that continues to work. The historical set includes many deprecated IDs, but none of these three exact OpenRouter IDs is among them. `solar-open2` and older Solar Pro/Mini IDs are native Upstage deprecations and do not match these routes. |
| `x-ai` | [8 IDs](openrouter-tool-models-live-2026-12-24.md#x-ai-8) | xAI key-scoped `GET /v1/language-models` plus individual model IDs/aliases. [API reference](https://docs.x.ai/docs/api-reference#list-language-models). | The direct xAI adapter consumes the live catalog and model metadata (modalities, context and reasoning). There is no cross-provider retirement heuristic. OpenRouter routes use OpenRouter expiry. |
| `xiaomi` | [4 IDs](openrouter-tool-models-live-2026-12-24.md#xiaomi-4) | Xiaomi MiMo key-scoped [`GET https://api.xiaomimimo.com/v1/models`](https://mimo.mi.com/docs/en-US/api/model/list-models-get) and [current model catalog](https://mimo.mi.com/docs/quick-start/model). | Native API returns exact account model IDs (current docs show MiMo v2.5 ASR/TTS and v2.6 Flash/Pro/UltraSpeed). It does not expose a lifecycle field in the list response shown; use current list and separate official release/deprecation notice. |
| `z-ai` | [21 IDs](openrouter-tool-models-live-2026-12-24.md#z-ai-21) | Z.ai's official [developer documentation](https://docs.z.ai/devpack/overview) currently names GLM-5.4, GLM-5.3 and GLM-5.3-Flash as supported models. | The current supported-model list corroborates those named families but does not enumerate all 21 OpenRouter IDs or expose a complete per-ID retirement contract. Older exact IDs remain unclassified unless Z.ai publishes an applicable lifecycle notice; do not apply a blanket GLM version cutoff. |

## Native AgentBus catalog adapters (separate from the 43 OpenRouter namespaces)

| Native access path | Exact method | Lifecycle/availability decision |
|---|---|---|
| Anthropic API key | `GET /v1/models`, `lifecycle[]=active`, pagination via `has_more`/`last_id` | Keep only `active`; exclude `deprecated` and `retired`. |
| OpenAI API key | `GET /v1/models`, authenticated organization, pagination via `has_more`/`last_id` | Exclude any model with non-null `shutdown_date` because OpenAI marks it Deprecated at announcement; keep null. |
| Gemini Developer API key | `GET /v1beta/models`, `supportedGenerationMethods` plus Google's exact ID-by-ID lifecycle table | Exclude exact deprecated aliases and every ID with a published shutdown date; this table is not used for Antigravity/Vertex/OpenRouter. |
| Antigravity subscription and API-key mode | `agy models` in the relevant signed-in CLI/account context; API-key mode uses its own `KeyModelLister` behavior | Exact CLI-accepted catalog per runner/account. Do not replace with Google's broader Gemini API list. |
| Claude Code subscription | `--model` aliases `opus`, `fable`, `sonnet`, `haiku` | Aliases resolve in the installed CLI/account; full model IDs remain exact custom input. |
| Codex subscription | runner-reported Codex model cache/`codex debug models` | Exact signed-in account and CLI visibility on each runner. |
| xAI provider | `GET /v1/language-models` with xAI API key | Exact live language model/alias list and per-model metadata. |
| Ollama provider | `GET /api/tags` then `POST /api/show` per installed tag | Offer only installed tags whose details prove `completion` and `tools`; no cloud deprecation filter. |

## Current route removals from OpenRouter evidence

All 22 exact route IDs with non-null expiration dates are in the full live
capture, annotated `DEPRECATED — expires YYYY-MM-DD`. In brief they are:

| Expiration | Exact route IDs |
|---|---|
| 2026-12-24 | `thinkingmachines/inkling-small` |
| 2026-12-28 | `anthropic/claude-opus-4.1:batch`, `google/gemini-2.5-pro-preview`, `google/gemini-3.1-flash-lite-preview` |
| 2026-12-31 | `mistralai/codestral-2508`, `mistralai/codestral-2508:batch` |
| 2027-01-08 | `anthropic/claude-opus-4.1` |
| 2027-01-10 | `inclusionai/lingsante-3.1-air-vl` |
| 2027-01-13 | `openai/gpt-4o-2024-05-13` |
| 2027-01-14 | `openai/gpt-4.1-mini`, `openai/gpt-4.1-mini:batch` |
| 2027-01-19 | `fireworks/ember-1`, `qwen/qwen3.8-2.4t-a95b` |
| 2027-01-20 | `openai/gpt-audio`, `openai/gpt-audio-mini` |
| 2027-01-26 | `moonshotai/kimi-k2.5` |
| 2027-01-28 | `google/gemini-3.6-flash`, `google/gemini-3.6-flash:batch`, `google/gemini-3.7-flash`, `google/gemini-3.7-flash:batch` |
| 2027-02-09 | `openai/gpt-5`, `openai/gpt-5-nano` |

These are **OpenRouter route** removals only. For a direct native API, use the
native table above. For a route hosted by a third party, use the route's own
OpenRouter expiry (and any independently documented serving-platform
restrictions that are proven to apply to that specific endpoint).

Three more routes are excluded by a different, verified rule: a native
publisher's announced deprecation is applied to an OpenRouter route only when
the route's current endpoint inventory shows that **every** available host is
that publisher. On 2026-12-24 this adds `mistralai/mistral-medium-3-5`,
`mistralai/mistral-medium-3-5:batch`, and
`mistralai/mistral-large-2512:batch`. The host check is dynamic and
fail-open: an empty/failed endpoint lookup or any non-Mistral endpoint leaves
the route available under OpenRouter's own `expiration_date` rule. It retains
`mistralai/mistral-large-2512` because Amazon Bedrock is also an endpoint host.

### Per-route exclusion audit

The following rows are the complete exclusion ledger extracted from the
2026-12-24 live OpenRouter response preserved in
`openrouter-tool-models-live-2026-12-24.json`. In every row, the triggering
source field is OpenRouter's exact `data[].expiration_date` field. OpenRouter
defines this as the deprecation date for that exact model endpoint; `null`
means no deprecation date is announced. AgentBus treats a non-null value as a
do-not-offer signal immediately, including when the date is in the future.
This is intentionally stricter than waiting for the endpoint to stop serving:
the picker is for new agent assignments, and a route already announced for
deprecation should not be presented as a current choice. The date below is
the published route deprecation/expiration date, not a claim that the route
was already unreachable on 2026-12-24.

| Exact OpenRouter route ID | `expiration_date` | Triggering API field | Why excluded from new AgentBus selection |
|---|---|---|---|
| `thinkingmachines/inkling-small` | `2026-12-24` | `data[].expiration_date` (non-null) | OpenRouter has assigned this exact route a deprecation date. The date is the audit date; it is not offered for new assignments from this point. |
| `anthropic/claude-opus-4.1:batch` | `2026-12-28` | `data[].expiration_date` (non-null) | This batch endpoint is explicitly scheduled for OpenRouter route deprecation; a scheduled-for-deprecation route is not a current new-agent choice. |
| `google/gemini-2.5-pro-preview` | `2026-12-28` | `data[].expiration_date` (non-null) | OpenRouter explicitly schedules this exact route for deprecation; the preview label is not the reason—the route-owned date is. |
| `google/gemini-3.1-flash-lite-preview` | `2026-12-28` | `data[].expiration_date` (non-null) | OpenRouter explicitly schedules this exact route for deprecation; the preview label is not the reason—the route-owned date is. |
| `mistralai/codestral-2508` | `2026-12-31` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact route, so it is not offered for new assignments ahead of its expiry. |
| `mistralai/codestral-2508:batch` | `2026-12-31` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this separate batch route, so it is not offered for new assignments ahead of its expiry. |
| `anthropic/claude-opus-4.1` | `2027-01-08` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact route; future-dated routes are excluded immediately rather than newly assigned shortly before expiry. |
| `inclusionai/lingsante-3.1-air-vl` | `2027-01-10` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact route. This does not imply InclusionAI's whole family is retired. |
| `openai/gpt-4o-2024-05-13` | `2027-01-13` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact route. This decision is based on OpenRouter's route field, not OpenAI's separate direct-API lifecycle. |
| `openai/gpt-4.1-mini` | `2027-01-14` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact route; it is excluded from new assignments before the scheduled date. |
| `openai/gpt-4.1-mini:batch` | `2027-01-14` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this separate batch route; it is excluded from new assignments before the scheduled date. |
| `fireworks/ember-1` | `2027-01-19` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact Fireworks route. This does not establish that Fireworks has retired the model across its own platform. |
| `qwen/qwen3.8-2.4t-a95b` | `2027-01-19` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact Qwen route; the decision does not apply to other Qwen IDs or hosting surfaces. |
| `openai/gpt-audio` | `2027-01-20` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact route; OpenAI's native model status is a separate catalog decision. |
| `openai/gpt-audio-mini` | `2027-01-20` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact route; OpenAI's native model status is a separate catalog decision. |
| `moonshotai/kimi-k2.5` | `2027-01-26` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact route; this does not remove other Kimi routes or assert that Moonshot's direct API has the same date. |
| `google/gemini-3.6-flash` | `2027-01-28` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact route; Google's direct Gemini lifecycle is not substituted for this route's own date. |
| `google/gemini-3.6-flash:batch` | `2027-01-28` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this separate batch route; Google's direct Gemini lifecycle is not substituted for this route's own date. |
| `google/gemini-3.7-flash` | `2027-01-28` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact route. This is separate from Google's direct-API alias policy and is not inferred from it. |
| `google/gemini-3.7-flash:batch` | `2027-01-28` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this separate batch route. This is separate from Google's direct-API alias policy and is not inferred from it. |
| `openai/gpt-5` | `2027-02-09` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact route; this does not claim the direct OpenAI API model has the same lifecycle. |
| `openai/gpt-5-nano` | `2027-02-09` | `data[].expiration_date` (non-null) | OpenRouter has announced deprecation for this exact route; this does not claim the direct OpenAI API model has the same lifecycle. |

**Count reconciliation:** 22 rows above have a non-null `expiration_date`;
the same captured response contains 398 tool-capable routes total, leaving
376 with `expiration_date: null` (or no published date) after the OpenRouter
route-expiry filter. The separately verified Mistral host lifecycle removes
three routes from those 376, leaving 373 in this public point-in-time sample
after both implemented filters. The route-host result is dynamic and may
change; an account-filtered `/models/user` response may also contain a
different set. The 22 route-expiry records and three extra Mistral exclusions
are catalog-selection decisions only. AgentBus cannot delete these models from
OpenRouter, and the exact IDs/metadata remain in Git as historical audit
evidence rather than selectable catalog entries.

## Remaining audit work

This is **not a completed sign-off for every one of the 398 exact model IDs**.
The endpoint-host capture is complete for 395/398 routes, but endpoint identity
is only one half of the work. Three route-detail lookups returned 404. The
following exact-ID gaps remain: RadixArk and Reflection need lifecycle-policy
checks beyond their model-card identity; Relace needs a primary publisher
catalog/lifecycle contract; Sakana's `sakana/fugu-ultra-v2` still does not
literally match the documented `fugu-ultra-v2.0` ID; Tencent's
`tencent/hy4-flash` needs a direct catalog match; and all 21 Z.AI routes need
individual matching against its live API catalog. Google dated endpoint
variants and NVIDIA's NIM-hosted Omni variant remain explicit unresolved cases
in the endpoint-host audit. Elorian, KT and both StepFun routes have now been
matched to exact official model identities; Upstage's three live IDs have also
been matched to its current catalog/alias history. Do not treat namespace
coverage as proof that every route is lifecycle-verified. Until exact lifecycle
evidence is available, retain a route unless OpenRouter itself has a non-null
`expiration_date` or a separately documented host-specific rule is proven to
apply. The live list and route expiry filter remain in force.

### Exact-ID follow-up completed 2026-12-24/25

| Exact OpenRouter route ID | Primary-source match | Host/lifecycle conclusion |
|---|---|---|
| `elorian/glimpse` | Elorian's [official model page](https://elorian.ai/models) and [Glimpse release](https://elorian.ai/blog/introducing-glimpse) identify Glimpse as its visual-thinking model. | OpenRouter endpoint is Together. Keep; do not apply a native Elorian lifecycle to a third-party endpoint. No exact retirement notice found. |
| `kt/midm-k-3.0-pro` | KT's [official Token Factory model page](https://tokenfactory.kt.com/models/kt/midm-k-3.0-pro) gives the exact ID. | KT-hosted endpoint and exact model match. Keep; no exact retirement notice found. |
| `stepfun/step-5` | StepFun's [official Step 5 guide](https://platform.stepfun.com/docs/zh/guides/models/step-5) explicitly identifies model ID `step-5`. | StepFun and Together endpoints both exist. Keep; publisher-native lifecycle cannot govern the Together endpoint. |
| `upstage/solar-mini-4-5` | Upstage's [model history](https://console.upstage.ai/docs/models/history) identifies `solar-mini-4-5` as the current alias for Solar Mini 4.5. | Keep. It is not the deprecated `solar-mini-4-5-preview` or `solar-mini-4-260922` snapshot. |
| `upstage/solar-pro-4-contributor` | Upstage's [model history](https://console.upstage.ai/docs/models/history) identifies the contributor alias and its exact backing model. | Keep. Current contributor mode; not the deprecated Solar Pro 3 snapshots. |
| `upstage/solar-pro4` | Upstage's [API model guide](https://console.upstage.ai/docs/capabilities/generate/chat) explicitly says `solar-pro4` is a previous alias that continues to work. | Keep. Previous alias does not mean deprecated; the source explicitly confirms continued operation. |
| `sakana/fugu-max`, `sakana/fugu-ultra`, `sakana/sakana-namazu` | Sakana's [official model catalog](https://console.sakana.ai/models), [API guide](https://console.sakana.ai/get-started), and [Namazu model page](https://console.sakana.ai/models?model=sakana-namazu) list these IDs/aliases. | Keep. `sakana-namazu` is the documented alias for `sakana-namazu-v1.0`; no retirement notice applies to these exact IDs. `sakana/fugu-ultra-v2` remains unresolved because the source spells the version `fugu-ultra-v2.0`. |
