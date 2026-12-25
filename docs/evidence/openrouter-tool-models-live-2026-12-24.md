# OpenRouter live tool-capable model catalog — 2026-12-24

Captured from `GET https://openrouter.ai/api/v1/models?supported_parameters=tools` on 2026-12-24. This is a point-in-time audit capture, not a fallback catalog.

**398 exact model routes across 43 publisher namespaces.** 22 routes have an OpenRouter `expiration_date` and are excluded from new-agent selection; 376 routes have no announced OpenRouter expiration.

## Lifecycle rule

OpenRouter documents `expiration_date` as the deprecation date for this exact model endpoint (`null` means no deprecation date). AgentBus excludes every route with a non-null value, including future dates. Publisher-native lifecycle notices are not copied onto these routes because an OpenRouter `author/model` can be served by third-party endpoints with different lifecycle contracts.

## Namespace inventory

| Publisher namespace | Routes | Expiring routes |
|---|---:|---:|
| `aion-labs` | 5 | 0 |
| `amazon` | 7 | 0 |
| `anthropic` | 38 | 2 |
| `baidu` | 2 | 0 |
| `bytedance-seed` | 3 | 0 |
| `cohere` | 5 | 0 |
| `deepseek` | 21 | 0 |
| `elorian` | 1 | 0 |
| `fireworks` | 1 | 1 |
| `google` | 43 | 6 |
| `ibm-granite` | 1 | 0 |
| `inclusionai` | 4 | 1 |
| `kt` | 1 | 0 |
| `liquid` | 3 | 0 |
| `meta` | 10 | 0 |
| `meta-llama` | 5 | 0 |
| `minimax` | 6 | 0 |
| `mistralai` | 19 | 2 |
| `moonshotai` | 9 | 1 |
| `motif-technologies` | 1 | 0 |
| `nex-agi` | 1 | 0 |
| `nvidia` | 8 | 0 |
| `openai` | 91 | 7 |
| `particle-ai` | 2 | 0 |
| `perceptron` | 1 | 0 |
| `prime-intellect` | 2 | 0 |
| `prism-ml` | 2 | 0 |
| `qwen` | 46 | 1 |
| `radixark` | 1 | 0 |
| `recursive` | 1 | 0 |
| `reflection` | 1 | 0 |
| `rekaai` | 1 | 0 |
| `relace` | 1 | 0 |
| `sakana` | 4 | 0 |
| `scaledown` | 2 | 0 |
| `stepfun` | 2 | 0 |
| `subquadratic` | 1 | 0 |
| `tencent` | 3 | 0 |
| `thinkingmachines` | 7 | 1 |
| `upstage` | 3 | 0 |
| `x-ai` | 8 | 0 |
| `xiaomi` | 4 | 0 |
| `z-ai` | 21 | 0 |

## Exact model routes

### aion-labs (5)
- `aion-labs/aion-2.0` — AionLabs: Aion-2.0 — context 131072
- `aion-labs/aion-3.0` — AionLabs: Aion-3.0 — context 131072
- `aion-labs/aion-3.0-mini` — AionLabs: Aion-3.0-Mini — context 131072
- `aion-labs/aion-3.5` — AionLabs: Aion 3.5 — context 262144
- `aion-labs/aion-3.5-mini` — AionLabs: Aion 3.5 Mini — context 262144

### amazon (7)
- `amazon/ergo-1.0` — Amazon Ergo — context 1048568
- `amazon/ergo-1.0:batch` — Amazon Ergo (batch) — context 1048568
- `amazon/ergo-1.0:tee` — Amazon Ergo (TEE) — context 1048568
- `amazon/nova-2-lite-v1` — Amazon: Nova 2 Lite — context 1000000
- `amazon/nova-lite-v1` — Amazon: Nova Lite 1.0 — context 300000
- `amazon/nova-micro-v1` — Amazon: Nova Micro 1.0 — context 128000
- `amazon/nova-pro-v1` — Amazon: Nova Pro 1.0 — context 300000

### anthropic (38)
- `anthropic/claude-fable-5` — Anthropic: Claude Fable 5 — context 1000000
- `anthropic/claude-fable-5.1` — Anthropic: Claude Fable 5.1 — context 1000000
- `anthropic/claude-fable-5.1:batch` — Anthropic: Claude Fable 5.1 (batch) — context 1000000
- `anthropic/claude-fable-5.2` — Anthropic: Claude Fable 5.2 — context 1000000
- `anthropic/claude-fable-5.2:batch` — Anthropic: Claude Fable 5.2 (batch) — context 1000000
- `anthropic/claude-fable-5:batch` — Anthropic: Claude Fable 5 (batch) — context 1000000
- `anthropic/claude-haiku-4.5` — Anthropic: Claude Haiku 4.5 — context 200000
- `anthropic/claude-haiku-4.5:batch` — Anthropic: Claude Haiku 4.5 (batch) — context 200000
- `anthropic/claude-haiku-5.5` — Anthropic: Claude Haiku 5.5 — context 1000000
- `anthropic/claude-haiku-5.5:batch` — Anthropic: Claude Haiku 5.5 (batch) — context 1000000
- `anthropic/claude-mythos-5` — Anthropic: Claude Mythos 5 — context 1000000
- `anthropic/claude-mythos-5.1` — Anthropic: Claude Mythos 5.1 — context 1000000
- `anthropic/claude-mythos-5.2` — Anthropic: Claude Mythos 5.2 — context 1000000
- `anthropic/claude-opus-4.1` — Anthropic: Claude Opus 4.1 — **DEPRECATED — expires 2027-01-08**; context 200000
- `anthropic/claude-opus-4.1:batch` — Anthropic: Claude Opus 4.1 (batch) — **DEPRECATED — expires 2026-12-28**; context 200000
- `anthropic/claude-opus-4.5` — Anthropic: Claude Opus 4.5 — context 200000
- `anthropic/claude-opus-4.5:batch` — Anthropic: Claude Opus 4.5 (batch) — context 200000
- `anthropic/claude-opus-4.6` — Anthropic: Claude Opus 4.6 — context 1000000
- `anthropic/claude-opus-4.6:batch` — Anthropic: Claude Opus 4.6 (batch) — context 1000000
- `anthropic/claude-opus-4.7` — Anthropic: Claude Opus 4.7 — context 1000000
- `anthropic/claude-opus-4.7:batch` — Anthropic: Claude Opus 4.7 (batch) — context 1000000
- `anthropic/claude-opus-4.8` — Anthropic: Claude Opus 4.8 — context 1000000
- `anthropic/claude-opus-4.8:batch` — Anthropic: Claude Opus 4.8 (batch) — context 1000000
- `anthropic/claude-opus-5` — Anthropic: Claude Opus 5 — context 1000000
- `anthropic/claude-opus-5.5` — Anthropic: Claude Opus 5.5 — context 1000000
- `anthropic/claude-opus-5.5:batch` — Anthropic: Claude Opus 5.5 (batch) — context 1000000
- `anthropic/claude-opus-5.6` — Anthropic: Claude Opus 5.6 — context 1000000
- `anthropic/claude-opus-5.6:batch` — Anthropic: Claude Opus 5.6 (batch) — context 1000000
- `anthropic/claude-opus-5:batch` — Anthropic: Claude Opus 5 (batch) — context 1000000
- `anthropic/claude-sonnet-4.5` — Anthropic: Claude Sonnet 4.5 — context 1000000
- `anthropic/claude-sonnet-4.6` — Anthropic: Claude Sonnet 4.6 — context 1000000
- `anthropic/claude-sonnet-4.6:batch` — Anthropic: Claude Sonnet 4.6 (batch) — context 1000000
- `anthropic/claude-sonnet-5` — Anthropic: Claude Sonnet 5 — context 1000000
- `anthropic/claude-sonnet-5.5` — Anthropic: Claude Sonnet 5.5 — context 1000000
- `anthropic/claude-sonnet-5.5:batch` — Anthropic: Claude Sonnet 5.5 (batch) — context 1000000
- `anthropic/claude-sonnet-5.6` — Anthropic: Claude Sonnet 5.6 — context 1000000
- `anthropic/claude-sonnet-5.6:batch` — Anthropic: Claude Sonnet 5.6 (batch) — context 1000000
- `anthropic/claude-sonnet-5:batch` — Anthropic: Claude Sonnet 5 (batch) — context 1000000

### baidu (2)
- `baidu/ernie-5.5-flash-preview` — Baidu: ERNIE-5.5-Flash-Preview — context 1024000
- `baidu/ernie-light-dt-1.0-intl` — Baidu: ERNIE-Light-DT-1.0 — context 1024000

### bytedance-seed (3)
- `bytedance-seed/seed-2.0-lite` — ByteDance Seed: Seed-2.0-Lite — context 256000
- `bytedance-seed/seed-2.0-mini` — ByteDance Seed: Seed-2.0-Mini — context 256000
- `bytedance-seed/seed-2-1-turbo` — ByteDance Seed: Seed 2.1 Turbo — context 262144

### cohere (5)
- `cohere/command-a` — Cohere: Command A — context 256000
- `cohere/command-a-plus` — Cohere: Command A+ — context 192000
- `cohere/command-r-08-2024` — Cohere: Command R (08-2024) — context 128000
- `cohere/command-r7b-12-2024` — Cohere: Command R7B (12-2024) — context 128000
- `cohere/command-r-plus-08-2024` — Cohere: Command R+ (08-2024) — context 128000

### deepseek (21)
- `deepseek/deepseek-chat` — DeepSeek: DeepSeek V3 — context 131072
- `deepseek/deepseek-chat-v3.1` — DeepSeek: DeepSeek V3.1 — context 131072
- `deepseek/deepseek-chat-v3-0324` — DeepSeek: DeepSeek V3 0324 — context 131072
- `deepseek/deepseek-r1-0528` — DeepSeek: R1 0528 — context 163840
- `deepseek/deepseek-v3.1-terminus` — DeepSeek: DeepSeek V3.1 Terminus — context 131072
- `deepseek/deepseek-v3.2` — DeepSeek: DeepSeek V3.2 — context 131072
- `deepseek/deepseek-v3.2-exp` — DeepSeek: DeepSeek V3.2 Exp — context 131072
- `deepseek/deepseek-v4.1-flash` — DeepSeek: DeepSeek V4.1 Flash — context 1048576
- `deepseek/deepseek-v4.1-flash:batch` — DeepSeek: DeepSeek V4.1 Flash (batch) — context 1048576
- `deepseek/deepseek-v4.1-flash-1017` — DeepSeek: DeepSeek V4.1 Flash 1017 — context 1048576
- `deepseek/deepseek-v4.1-flash-1017:batch` — DeepSeek: DeepSeek V4.1 Flash 1017 (batch) — context 1048576
- `deepseek/deepseek-v4.1-flash-1017:tee` — DeepSeek: DeepSeek V4.1 Flash 1017 (TEE) — context 1048576
- `deepseek/deepseek-v4.1-flash-1214` — DeepSeek: DeepSeek V4.1 Flash 1214 — context 1048576
- `deepseek/deepseek-v4.1-flash-1214:batch` — DeepSeek: DeepSeek V4.1 Flash 1214 (batch) — context 1048576
- `deepseek/deepseek-v4.1-flash-1214:tee` — DeepSeek: DeepSeek V4.1 Flash 1214 (TEE) — context 1048576
- `deepseek/deepseek-v4-flash` — DeepSeek: DeepSeek V4 Flash 0423 — context 1048576
- `deepseek/deepseek-v4-flash-0731` — DeepSeek: DeepSeek V4 Flash 0731 — context 1048576
- `deepseek/deepseek-v4-flash-0731:batch` — DeepSeek: DeepSeek V4 Flash 0731 (batch) — context 1048576
- `deepseek/deepseek-v4-flash-vision-exp` — DeepSeek: DeepSeek V4 Flash Vision Exp — context 1048576
- `deepseek/deepseek-v4-pro` — DeepSeek: DeepSeek V4 Pro 0423 — context 1048576
- `deepseek/deepseek-v4-pro-0813` — DeepSeek: DeepSeek V4 Pro 0813 — context 1048576

### elorian (1)
- `elorian/glimpse` — Elorian: Glimpse — context 262144

### fireworks (1)
- `fireworks/ember-1` — Fireworks: Ember-1 — **DEPRECATED — expires 2027-01-19**; context 1048576

### google (43)
- `google/gemini-2.5-flash-lite` — Google: Gemini 2.5 Flash Lite — context 1048576
- `google/gemini-2.5-pro-preview` — Google: Gemini 2.5 Pro Preview 06-05 — **DEPRECATED — expires 2026-12-28**; context 1048576
- `google/gemini-3.1-flash-lite` — Google: Gemini 3.1 Flash Lite — context 1048576
- `google/gemini-3.1-flash-lite:batch` — Google: Gemini 3.1 Flash Lite (batch) — context 1048576
- `google/gemini-3.1-flash-lite-preview` — Google: Gemini 3.1 Flash Lite Preview — **DEPRECATED — expires 2026-12-28**; context 1048576
- `google/gemini-3.1-pro-preview` — Google: Gemini 3.1 Pro Preview — context 1048576
- `google/gemini-3.1-pro-preview:batch` — Google: Gemini 3.1 Pro Preview (batch) — context 1048576
- `google/gemini-3.1-pro-preview-customtools` — Google: Gemini 3.1 Pro Preview Custom Tools — context 1048756
- `google/gemini-3.5-flash` — Google: Gemini 3.5 Flash — context 1048576
- `google/gemini-3.5-flash:batch` — Google: Gemini 3.5 Flash (batch) — context 1048576
- `google/gemini-3.5-flash-lite` — Google: Gemini 3.5 Flash Lite — context 1048576
- `google/gemini-3.5-flash-lite:batch` — Google: Gemini 3.5 Flash Lite (batch) — context 1048576
- `google/gemini-3.6-flash` — Google: Gemini 3.6 Flash — **DEPRECATED — expires 2027-01-28**; context 1048576
- `google/gemini-3.6-flash:batch` — Google: Gemini 3.6 Flash (batch) — **DEPRECATED — expires 2027-01-28**; context 1048576
- `google/gemini-3.7-flash` — Google: Gemini 3.7 Flash — **DEPRECATED — expires 2027-01-28**; context 1048576
- `google/gemini-3.7-flash:batch` — Google: Gemini 3.7 Flash (batch) — **DEPRECATED — expires 2027-01-28**; context 1048576
- `google/gemini-3.8-flash` — Google: Gemini 3.8 Flash — context 1048576
- `google/gemini-3.8-flash:batch` — Google: Gemini 3.8 Flash (batch) — context 1048576
- `google/gemini-3-flash-preview` — Google: Gemini 3 Flash Preview — context 1048576
- `google/gemini-3-flash-preview:batch` — Google: Gemini 3 Flash Preview (batch) — context 1048576
- `google/gemini-3-pro-image` — Google: Nano Banana Pro (Gemini 3 Pro Image) — context 65536
- `google/gemini-4-argon` — Google: Gemini 4 Argon — context 1048576
- `google/gemini-4-argon:batch` — Google: Gemini 4 Argon (batch) — context 1048576
- `google/gemini-4-carbon` — Google: Gemini 4 Carbon — context 1048576
- `google/gemini-4-carbon:batch` — Google: Gemini 4 Carbon (batch) — context 1048576
- `google/gemini-4-hydrogen` — Google: Gemini 4 Hydrogen — context 1048576
- `google/gemini-4-hydrogen:batch` — Google: Gemini 4 Hydrogen (batch) — context 1048576
- `google/gemini-4-neon` — Google: Gemini 4 Neon — context 1048576
- `google/gemini-4-neon:batch` — Google: Gemini 4 Neon (batch) — context 1048576
- `google/gemini-helium` — Google: Gemini Helium — context 1048576
- `google/gemini-helium:batch` — Google: Gemini Helium (batch) — context 1048576
- `google/gemini-nano-banana-2.1` — Google: Nano Banana 2.1 — context 65536
- `google/gemini-nano-banana-2.1:batch` — Google: Nano Banana 2.1 (batch) — context 65536
- `google/gemini-nano-banana-3` — Google: Nano Banana 3 — context 131072
- `google/gemini-nano-banana-3:batch` — Google: Nano Banana 3 (batch) — context 131072
- `google/gemma-3-12b-it` — Google: Gemma 3 12B — context 131072
- `google/gemma-3-27b-it` — Google: Gemma 3 27B — context 131072
- `google/gemma-4-26b-a4b-it` — Google: Gemma 4 26B A4B  — context 262144
- `google/gemma-4-26b-a4b-it:free` — Google: Gemma 4 26B A4B  (free) — context 262144
- `google/gemma-4-26b-a4b-it:tee` — Google: Gemma 4 26B A4B  (TEE) — context 262144
- `google/gemma-4-31b-it` — Google: Gemma 4 31B — context 262144
- `google/gemma-4-31b-it:free` — Google: Gemma 4 31B (free) — context 262144
- `google/gemma-4-31b-it:tee` — Google: Gemma 4 31B (TEE) — context 262144

### ibm-granite (1)
- `ibm-granite/granite-4.2-8b` — IBM: Granite 4.2 8B — context 131072

### inclusionai (4)
- `inclusionai/ling-3.1-flash` — inclusionAI: Ling 3.1 Flash — context 262144
- `inclusionai/ling-3.2-air` — inclusionAI: Ling 3.2 Air — context 262144
- `inclusionai/ling-3.2-flash` — inclusionAI: Ling 3.2 Flash — context 1048576
- `inclusionai/lingsante-3.1-air-vl` — inclusionAI: LingSante 3.1 Air VL — **DEPRECATED — expires 2027-01-10**; context 131072

### kt (1)
- `kt/midm-k-3.0-pro` — KT: Mi:dm K 3.0 Pro — context 262144

### liquid (3)
- `liquid/lfm-2.5-24b-a2b` — LiquidAI: LFM2.5-24B-A2B — context 128000
- `liquid/lfm-3-1.7b` — LiquidAI: LFM3-1.7B — context 262144
- `liquid/lfm-3-1.7b:free` — LiquidAI: LFM3-1.7B (free) — context 262144

### meta (10)
- `meta/muse-ember` — Meta: Muse Ember — context 1048576
- `meta/muse-ember-1.1` — Meta: Muse Ember 1.1 — context 1048576
- `meta/muse-glimmer-1.5` — Meta: Muse Glimmer 1.5 — context 1048576
- `meta/muse-glimmer-30b` — Meta: Muse Glimmer 30B — context 131072
- `meta/muse-glimmer-30b:batch` — Meta: Muse Glimmer 30B (batch) — context 131072
- `meta/muse-spark-1.1` — Meta: Muse Spark 1.1 — context 1048576
- `meta/muse-spark-1.2` — Meta: Muse Spark 1.2 — context 1048576
- `meta/muse-spark-1.3` — Meta: Muse Spark 1.3 — context 1048576
- `meta/muse-spark-open` — Meta: Muse Spark Open — context 1048576
- `meta/muse-wonder` — Meta: Muse Wonder — context 1048576

### meta-llama (5)
- `meta-llama/llama-3.1-70b-instruct` — Meta: Llama 3.1 70B Instruct — context 131072
- `meta-llama/llama-3.1-8b-instruct` — Meta: Llama 3.1 8B Instruct — context 131072
- `meta-llama/llama-3.3-70b-instruct` — Meta: Llama 3.3 70B Instruct — context 131072
- `meta-llama/llama-4-maverick` — Meta: Llama 4 Maverick — context 1048576
- `meta-llama/llama-4-scout` — Meta: Llama 4 Scout — context 10000000

### minimax (6)
- `minimax/minimax-m2.5` — MiniMax: MiniMax M2.5 — context 204800
- `minimax/minimax-m2.7` — MiniMax: MiniMax M2.7 — context 204800
- `minimax/minimax-m3` — MiniMax: MiniMax M3 — context 1048576
- `minimax/minimax-m3.1-flash` — MiniMax: MiniMax M3.1 Flash — context 1048576
- `minimax/minimax-m3:batch` — MiniMax: MiniMax M3 (batch) — context 1048576
- `minimax/minimax-m4` — MiniMax: MiniMax M4 — context 1000000

### mistralai (19)
- `mistralai/codestral-2508` — Mistral: Codestral 2508 — **DEPRECATED — expires 2026-12-31**; context 256000
- `mistralai/codestral-2508:batch` — Mistral: Codestral 2508 (batch) — **DEPRECATED — expires 2026-12-31**; context 256000
- `mistralai/ministral-14b-2512` — Mistral: Ministral 3 14B 2512 — context 128000
- `mistralai/ministral-3b-2512` — Mistral: Ministral 3 3B 2512 — context 128000
- `mistralai/ministral-8b-2512` — Mistral: Ministral 3 8B 2512 — context 128000
- `mistralai/ministral-8b-2512:batch` — Mistral: Ministral 3 8B 2512 (batch) — context 128000
- `mistralai/mistral-5-flash` — Mistral: Mistral 5 Flash — context 1048576
- `mistralai/mistral-5-nano` — Mistral: Mistral 5 Nano — context 1048576
- `mistralai/mistral-large-2512` — Mistral: Mistral Large 3 2512 — context 256000
- `mistralai/mistral-large-2512:batch` — Mistral: Mistral Large 3 2512 (batch) — context 256000
- `mistralai/mistral-large-4-0` — Mistral: Mistral Large 4 — context 1048576
- `mistralai/mistral-medium-3-5` — Mistral: Mistral Medium 3.5 — context 262144
- `mistralai/mistral-medium-3-5:batch` — Mistral: Mistral Medium 3.5 (batch) — context 262144
- `mistralai/mistral-nemo` — Mistral: Mistral Nemo — context 131072
- `mistralai/mistral-small-2603` — Mistral: Mistral Small 4 — context 262144
- `mistralai/mistral-small-2603:batch` — Mistral: Mistral Small 4 (batch) — context 262144
- `mistralai/mistral-small-3.1-24b-instruct` — Mistral: Mistral Small 3.1 24B — context 128000
- `mistralai/mistral-small-3.2-24b-instruct` — Mistral: Mistral Small 3.2 24B — context 128000
- `mistralai/voxtral-small-24b-2507` — Mistral: Voxtral Small 24B 2507 — context 32000

### moonshotai (9)
- `moonshotai/kimi-k2.5` — MoonshotAI: Kimi K2.5 — **DEPRECATED — expires 2027-01-26**; context 262144
- `moonshotai/kimi-k2.6` — MoonshotAI: Kimi K2.6 — context 262144
- `moonshotai/kimi-k2.7-code` — MoonshotAI: Kimi K2.7 Code — context 262144
- `moonshotai/kimi-k3` — MoonshotAI: Kimi K3 — context 1048576
- `moonshotai/kimi-k3.1-pro` — MoonshotAI: Kimi K3.1 Pro — context 1048576
- `moonshotai/kimi-k3.1-pro:batch` — MoonshotAI: Kimi K3.1 Pro (batch) — context 1048576
- `moonshotai/kimi-k3.1-pro:tee` — MoonshotAI: Kimi K3.1 Pro (TEE) — context 1048576
- `moonshotai/kimi-k3:batch` — MoonshotAI: Kimi K3 (batch) — context 1048576
- `moonshotai/kimi-k3:tee` — MoonshotAI: Kimi K3 (TEE) — context 1048576

### motif-technologies (1)
- `motif-technologies/motif-3` — Motif Technologies: Motif 3 — context 262144

### nex-agi (1)
- `nex-agi/nex-ic` — Nex AGI: Nex-IC — context 262144

### nvidia (8)
- `nvidia/nemotron-3.5-lightning` — NVIDIA: Nemotron 3.5 Lightning — context 1000000
- `nvidia/nemotron-3.5-lightning:free` — NVIDIA: Nemotron 3.5 Lightning (free) — context 1000000
- `nvidia/nemotron-3.5-super-vl` — NVIDIA: Nemotron 3.5 Super VL — context 1000000
- `nvidia/nemotron-3.5-super-vl:free` — NVIDIA: Nemotron 3.5 Super VL (free) — context 1000000
- `nvidia/nemotron-3-nano-omni-30b-a3b-reasoning:free` — NVIDIA: Nemotron 3 Nano Omni (free) — context 256000
- `nvidia/nemotron-3-super-120b-a12b` — NVIDIA: Nemotron 3 Super — context 1000000
- `nvidia/nemotron-3-ultra-550b-a55b` — NVIDIA: Nemotron 3 Ultra — context 1000000
- `nvidia/nemotron-3-ultra-550b-a55b:free` — NVIDIA: Nemotron 3 Ultra (free) — context 1000000

### openai (91)
- `openai/gpt-4.1` — OpenAI: GPT-4.1 — context 1047576
- `openai/gpt-4.1:batch` — OpenAI: GPT-4.1 (batch) — context 1047576
- `openai/gpt-4.1-mini` — OpenAI: GPT-4.1 Mini — **DEPRECATED — expires 2027-01-14**; context 1047576
- `openai/gpt-4.1-mini:batch` — OpenAI: GPT-4.1 Mini (batch) — **DEPRECATED — expires 2027-01-14**; context 1047576
- `openai/gpt-4.1-nano` — OpenAI: GPT-4.1 Nano — context 1047576
- `openai/gpt-4o` — OpenAI: GPT-4o — context 128000
- `openai/gpt-4o:batch` — OpenAI: GPT-4o (batch) — context 128000
- `openai/gpt-4o-2024-05-13` — OpenAI: GPT-4o (2024-05-13) — **DEPRECATED — expires 2027-01-13**; context 128000
- `openai/gpt-4o-2024-08-06` — OpenAI: GPT-4o (2024-08-06) — context 128000
- `openai/gpt-4o-2024-11-20` — OpenAI: GPT-4o (2024-11-20) — context 128000
- `openai/gpt-4o-mini` — OpenAI: GPT-4o-mini — context 128000
- `openai/gpt-4o-mini:batch` — OpenAI: GPT-4o-mini (batch) — context 128000
- `openai/gpt-4o-mini-2024-07-18` — OpenAI: GPT-4o-mini (2024-07-18) — context 128000
- `openai/gpt-5` — OpenAI: GPT-5 — **DEPRECATED — expires 2027-02-09**; context 400000
- `openai/gpt-5.1` — OpenAI: GPT-5.1 — context 400000
- `openai/gpt-5.1:batch` — OpenAI: GPT-5.1 (batch) — context 400000
- `openai/gpt-5.1-codex` — OpenAI: GPT-5.1-Codex — context 400000
- `openai/gpt-5.1-codex-max` — OpenAI: GPT-5.1-Codex-Max — context 400000
- `openai/gpt-5.1-codex-mini` — OpenAI: GPT-5.1-Codex-Mini — context 400000
- `openai/gpt-5.2` — OpenAI: GPT-5.2 — context 400000
- `openai/gpt-5.2:batch` — OpenAI: GPT-5.2 (batch) — context 400000
- `openai/gpt-5.2-chat` — OpenAI: GPT-5.2 Chat — context 128000
- `openai/gpt-5.2-codex` — OpenAI: GPT-5.2-Codex — context 400000
- `openai/gpt-5.2-pro` — OpenAI: GPT-5.2 Pro — context 400000
- `openai/gpt-5.2-pro:batch` — OpenAI: GPT-5.2 Pro (batch) — context 400000
- `openai/gpt-5.3-codex` — OpenAI: GPT-5.3-Codex — context 400000
- `openai/gpt-5.4` — OpenAI: GPT-5.4 — context 1050000
- `openai/gpt-5.4:batch` — OpenAI: GPT-5.4 (batch) — context 1050000
- `openai/gpt-5.4-mini` — OpenAI: GPT-5.4 Mini — context 400000
- `openai/gpt-5.4-mini:batch` — OpenAI: GPT-5.4 Mini (batch) — context 400000
- `openai/gpt-5.4-nano` — OpenAI: GPT-5.4 Nano — context 400000
- `openai/gpt-5.4-nano:batch` — OpenAI: GPT-5.4 Nano (batch) — context 400000
- `openai/gpt-5.4-pro` — OpenAI: GPT-5.4 Pro — context 1050000
- `openai/gpt-5.4-pro:batch` — OpenAI: GPT-5.4 Pro (batch) — context 1050000
- `openai/gpt-5.5` — OpenAI: GPT-5.5 — context 1050000
- `openai/gpt-5.5:batch` — OpenAI: GPT-5.5 (batch) — context 1050000
- `openai/gpt-5.5-pro` — OpenAI: GPT-5.5 Pro — context 1050000
- `openai/gpt-5.5-pro:batch` — OpenAI: GPT-5.5 Pro (batch) — context 1050000
- `openai/gpt-5.6-cyber` — OpenAI: GPT-5.6 Cyber — context 400000
- `openai/gpt-5.6-luna` — OpenAI: GPT-5.6 Luna — context 1050000
- `openai/gpt-5.6-luna:batch` — OpenAI: GPT-5.6 Luna (batch) — context 1050000
- `openai/gpt-5.6-luna-pro` — OpenAI: GPT-5.6 Luna Pro — context 1050000
- `openai/gpt-5.6-luna-pro:batch` — OpenAI: GPT-5.6 Luna Pro (batch) — context 1050000
- `openai/gpt-5.6-sol` — OpenAI: GPT-5.6 Sol — context 1050000
- `openai/gpt-5.6-sol:batch` — OpenAI: GPT-5.6 Sol (batch) — context 1050000
- `openai/gpt-5.6-sol-pro` — OpenAI: GPT-5.6 Sol Pro — context 1050000
- `openai/gpt-5.6-sol-pro:batch` — OpenAI: GPT-5.6 Sol Pro (batch) — context 1050000
- `openai/gpt-5.6-terra` — OpenAI: GPT-5.6 Terra — context 1050000
- `openai/gpt-5.6-terra:batch` — OpenAI: GPT-5.6 Terra (batch) — context 1050000
- `openai/gpt-5.6-terra-pro` — OpenAI: GPT-5.6 Terra Pro — context 1050000
- `openai/gpt-5.6-terra-pro:batch` — OpenAI: GPT-5.6 Terra Pro (batch) — context 1050000
- `openai/gpt-5-mini` — OpenAI: GPT-5 Mini — context 400000
- `openai/gpt-5-nano` — OpenAI: GPT-5 Nano — **DEPRECATED — expires 2027-02-09**; context 400000
- `openai/gpt-6.1-sol` — OpenAI: GPT-6.1 Sol — context 1050000
- `openai/gpt-6.1-sol:batch` — OpenAI: GPT-6.1 Sol (batch) — context 1050000
- `openai/gpt-6.1-sol-pro` — OpenAI: GPT-6.1 Sol Pro — context 1050000
- `openai/gpt-6.1-sol-pro:batch` — OpenAI: GPT-6.1 Sol Pro (batch) — context 1050000
- `openai/gpt-6.1-terra` — OpenAI: GPT-6.1 Terra — context 1050000
- `openai/gpt-6.1-terra:batch` — OpenAI: GPT-6.1 Terra (batch) — context 1050000
- `openai/gpt-6.1-terra-pro` — OpenAI: GPT-6.1 Terra Pro — context 1050000
- `openai/gpt-6.1-terra-pro:batch` — OpenAI: GPT-6.1 Terra Pro (batch) — context 1050000
- `openai/gpt-6.2-astra` — OpenAI: GPT-6.2 Astra — context 1050000
- `openai/gpt-6.2-astra:batch` — OpenAI: GPT-6.2 Astra (batch) — context 1050000
- `openai/gpt-6.2-astra-pro` — OpenAI: GPT-6.2 Astra Pro — context 1050000
- `openai/gpt-6.2-astra-pro:batch` — OpenAI: GPT-6.2 Astra Pro (batch) — context 1050000
- `openai/gpt-6.2-sol` — OpenAI: GPT-6.2 Sol — context 1050000
- `openai/gpt-6.2-sol:batch` — OpenAI: GPT-6.2 Sol (batch) — context 1050000
- `openai/gpt-6.2-sol-pro` — OpenAI: GPT-6.2 Sol Pro — context 1050000
- `openai/gpt-6.2-sol-pro:batch` — OpenAI: GPT-6.2 Sol Pro (batch) — context 1050000
- `openai/gpt-6.3-astra` — OpenAI: GPT-6.3 Astra — context 1050000
- `openai/gpt-6.3-astra:batch` — OpenAI: GPT-6.3 Astra (batch) — context 1050000
- `openai/gpt-6-astra` — OpenAI: GPT-6 Astra — context 1050000
- `openai/gpt-6-astra:batch` — OpenAI: GPT-6 Astra (batch) — context 1050000
- `openai/gpt-6-astra-pro` — OpenAI: GPT-6 Astra Pro — context 1050000
- `openai/gpt-6-astra-pro:batch` — OpenAI: GPT-6 Astra Pro (batch) — context 1050000
- `openai/gpt-6-luna` — OpenAI: GPT-6 Luna — context 1050000
- `openai/gpt-6-luna:batch` — OpenAI: GPT-6 Luna (batch) — context 1050000
- `openai/gpt-6-luna-pro` — OpenAI: GPT-6 Luna Pro — context 1050000
- `openai/gpt-6-luna-pro:batch` — OpenAI: GPT-6 Luna Pro (batch) — context 1050000
- `openai/gpt-6-sol` — OpenAI: GPT-6 Sol — context 1050000
- `openai/gpt-6-sol:batch` — OpenAI: GPT-6 Sol (batch) — context 1050000
- `openai/gpt-6-sol-pro` — OpenAI: GPT-6 Sol Pro — context 1050000
- `openai/gpt-6-sol-pro:batch` — OpenAI: GPT-6 Sol Pro (batch) — context 1050000
- `openai/gpt-audio` — OpenAI: GPT Audio — **DEPRECATED — expires 2027-01-20**; context 128000
- `openai/gpt-audio-mini` — OpenAI: GPT Audio Mini — **DEPRECATED — expires 2027-01-20**; context 128000
- `openai/gpt-chat-latest` — OpenAI: GPT Chat Latest — context 400000
- `openai/gpt-oss-120b` — OpenAI: gpt-oss-120b — context 131072
- `openai/gpt-oss-120b:batch` — OpenAI: gpt-oss-120b (batch) — context 131072
- `openai/gpt-oss-20b` — OpenAI: gpt-oss-20b — context 131072
- `openai/gpt-oss-20b:batch` — OpenAI: gpt-oss-20b (batch) — context 131072
- `openai/gpt-oss-safeguard-20b` — OpenAI: gpt-oss-safeguard-20b

### particle-ai (2)
- `particle-ai/particle-1` — Particle AI: Particle-1 — context 1048576
- `particle-ai/particle-1:free` — Particle AI: Particle-1 (free) — context 1048576

### perceptron (1)
- `perceptron/perceptron-mk1.5` — Perceptron: Perceptron Mk1.5 — context 36864

### prime-intellect (2)
- `prime-intellect/intellect-4` — Prime Intellect: INTELLECT-4 — context 1048576
- `prime-intellect/intellect-4:free` — Prime Intellect: INTELLECT-4 (free) — context 1048576

### prism-ml (2)
- `prism-ml/ternary-bonsai-2-27b` — PrismML: Ternary Bonsai 2 27B — context 262144
- `prism-ml/ternary-bonsai-2-9b` — PrismML: Ternary Bonsai 2 9B — context 262144

### qwen (46)
- `qwen/qwen-2.5-72b-instruct` — Qwen2.5 72B Instruct — context 131072
- `qwen/qwen3.5-122b-a10b` — Qwen: Qwen3.5-122B-A10B — context 262144
- `qwen/qwen3.5-27b` — Qwen: Qwen3.5-27B — context 256000
- `qwen/qwen3.5-27b:tee` — Qwen: Qwen3.5-27B (TEE) — context 256000
- `qwen/qwen3.5-35b-a3b` — Qwen: Qwen3.5-35B-A3B — context 256000
- `qwen/qwen3.5-397b-a17b` — Qwen: Qwen3.5 397B A17B — context 256000
- `qwen/qwen3.5-9b` — Qwen: Qwen3.5-9B — context 256000
- `qwen/qwen3.5-flash-02-23` — Qwen: Qwen3.5-Flash — context 1000000
- `qwen/qwen3.5-plus-02-15` — Qwen: Qwen3.5 Plus 2026-02-15 — context 1000000
- `qwen/qwen3.5-plus-20260420` — Qwen: Qwen3.5 Plus 2026-04-20 — context 1000000
- `qwen/qwen3.6-27b` — Qwen: Qwen3.6 27B — context 262144
- `qwen/qwen3.6-27b:tee` — Qwen: Qwen3.6 27B (TEE) — context 262144
- `qwen/qwen3.6-35b-a3b` — Qwen: Qwen3.6 35B A3B — context 262144
- `qwen/qwen3.6-flash` — Qwen: Qwen3.6 Flash — context 1000000
- `qwen/qwen3.6-plus` — Qwen: Qwen3.6 Plus — context 1000000
- `qwen/qwen3.7-flash` — Qwen: Qwen3.7 Flash — context 1000000
- `qwen/qwen3.7-max` — Qwen: Qwen3.7 Max — context 1000000
- `qwen/qwen3.7-plus` — Qwen: Qwen3.7 Plus — context 1000000
- `qwen/qwen3.7-plus:batch` — Qwen: Qwen3.7 Plus (batch) — context 1000000
- `qwen/qwen3.8-2.4t-a95b` — Qwen: Qwen3.8 2.4T A95B — **DEPRECATED — expires 2027-01-19**; context 1000000
- `qwen/qwen3.8-27b` — Qwen: Qwen3.8 27B — context 262144
- `qwen/qwen3.8-27b:batch` — Qwen: Qwen3.8 27B (batch) — context 262144
- `qwen/qwen3.8-27b:tee` — Qwen: Qwen3.8 27B (TEE) — context 262144
- `qwen/qwen3.8-flash` — Qwen: Qwen3.8 Flash — context 1000000
- `qwen/qwen3.8-max-0902` — Qwen: Qwen3.8 Max (0902) — context 1000000
- `qwen/qwen3.8-max-0902:batch` — Qwen: Qwen3.8 Max (0902) (batch) — context 1000000
- `qwen/qwen3.8-max-prime` — Qwen: Qwen3.8 Max Prime — context 1000000
- `qwen/qwen3.8-omni-flash` — Qwen: Qwen3.8 Omni Flash — context 1000000
- `qwen/qwen3-14b` — Qwen: Qwen3 14B — context 131702
- `qwen/qwen3-235b-a22b-2507` — Qwen: Qwen3 235B A22B Instruct 2507 — context 262144
- `qwen/qwen3-30b-a3b` — Qwen: Qwen3 30B A3B — context 131072
- `qwen/qwen3-30b-a3b-instruct-2507` — Qwen: Qwen3 30B A3B Instruct 2507 — context 131072
- `qwen/qwen3-32b` — Qwen: Qwen3 32B — context 131072
- `qwen/qwen3-coder` — Qwen: Qwen3 Coder 480B A35B — context 1048576
- `qwen/qwen3-coder-30b-a3b-instruct` — Qwen: Qwen3 Coder 30B A3B Instruct — context 262144
- `qwen/qwen3-coder-flash` — Qwen: Qwen3 Coder Flash — context 128000
- `qwen/qwen3-coder-next` — Qwen: Qwen3 Coder Next — context 262144
- `qwen/qwen3-next-80b-a3b-instruct` — Qwen: Qwen3 Next 80B A3B Instruct — context 262144
- `qwen/qwen3-vl-235b-a22b-instruct` — Qwen: Qwen3 VL 235B A22B Instruct — context 131072
- `qwen/qwen3-vl-30b-a3b-instruct` — Qwen: Qwen3 VL 30B A3B Instruct — context 262144
- `qwen/qwen3-vl-8b-instruct` — Qwen: Qwen3 VL 8B Instruct — context 256000
- `qwen/qwen4-35b-a3b` — Qwen: Qwen4 35B A3B — context 1000000
- `qwen/qwen4-35b-a3b:batch` — Qwen: Qwen4 35B A3B (batch) — context 1000000
- `qwen/qwen4-35b-a3b:tee` — Qwen: Qwen4 35B A3B (TEE) — context 1000000
- `qwen/qwen4-max` — Qwen: Qwen4 Max — context 1000000
- `qwen/qwen-plus` — Qwen: Qwen-Plus — context 131072

### radixark (1)
- `radixark/daisyrose-27b` — RadixArk: DaisyRose 27B — context 262144

### recursive (1)
- `recursive/flint-v1.1:free` — Recursive: Flint 1.1 (free) — context 262144

### reflection (1)
- `reflection/beam-1.0-501b-a23b` — Reflection: Beam 1.0 501B A23B — context 1048576

### rekaai (1)
- `rekaai/reka-edge` — Reka Edge — context 16384

### relace (1)
- `relace/relace-search` — Relace: Relace Search — context 256000

### sakana (4)
- `sakana/fugu-max` — Sakana: Fugu Max — context 1000000
- `sakana/fugu-ultra` — Sakana: Fugu Ultra — context 1000000
- `sakana/fugu-ultra-v2` — Sakana: Fugu Ultra v2 — context 1000000
- `sakana/sakana-namazu` — Sakana: Sakana Namazu — context 262144

### scaledown (2)
- `scaledown/toolcall:free` — ScaleDown: Toolcall (free) — context 1000000
- `scaledown/toolcall-fast` — ScaleDown: Toolcall Fast — context 100000

### stepfun (2)
- `stepfun/step-3.7-flash` — StepFun: Step 3.7 Flash — context 256000
- `stepfun/step-5` — StepFun: Step 5 — context 1000000

### subquadratic (1)
- `subquadratic/subq-savant-1.5` — Subquadratic: SubQ Savant 1.5 — context 4194304

### tencent (3)
- `tencent/hy4` — Tencent: Hy4 — context 1048576
- `tencent/hy4.1-flash` — Tencent: Hy4.1 flash — context 1048576
- `tencent/hy4-flash` — Tencent: Hy4 flash — context 1048576

### thinkingmachines (7)
- `thinkingmachines/inkling` — Thinking Machines: Inkling — context 1048576
- `thinkingmachines/inkling-2-mini` — Thinking Machines: Inkling 2 Mini — context 1048576
- `thinkingmachines/inkling-2-mini:tee` — Thinking Machines: Inkling 2 Mini (TEE) — context 1048576
- `thinkingmachines/inkling-2-small` — Thinking Machines: Inkling 2 Small — context 1048576
- `thinkingmachines/inkling-2-small:tee` — Thinking Machines: Inkling 2 Small (TEE) — context 1048576
- `thinkingmachines/inkling-small` — Thinking Machines: Inkling Small — **DEPRECATED — expires 2026-12-24**; context 1048576
- `thinkingmachines/inkling-small:batch` — Thinking Machines: Inkling Small (batch) — context 1048576

### upstage (3)
- `upstage/solar-mini-4-5` — Upstage: Solar Mini 4.5 — context 524288
- `upstage/solar-pro4` — Upstage: Solar Pro 4 — context 524288
- `upstage/solar-pro-4-contributor` — Upstage: Solar Pro 4 Contributor — context 524288

### x-ai (8)
- `x-ai/grok-4.20` — SpaceXSI: Grok 4.20 — context 2000000
- `x-ai/grok-4.3` — SpaceXSI: Grok 4.3 — context 1000000
- `x-ai/grok-4.3:batch` — SpaceXSI: Grok 4.3 (batch) — context 1000000
- `x-ai/grok-4.5` — SpaceXSI: Grok 4.5 — context 500000
- `x-ai/grok-4.6` — SpaceXSI: Grok 4.6 — context 500000
- `x-ai/grok-4.6:batch` — SpaceXSI: Grok 4.6 (batch) — context 500000
- `x-ai/grok-4.7` — SpaceXSI: Grok 4.7 — context 500000
- `x-ai/grok-4.7:batch` — SpaceXSI: Grok 4.7 (batch) — context 500000

### xiaomi (4)
- `xiaomi/mimo-v2.6-flash` — Xiaomi: MiMo-V2.6-Flash — context 1048576
- `xiaomi/mimo-v2.6-flash-mopd` — Xiaomi: MiMo-V2.6-Flash-MOPD — context 1048576
- `xiaomi/mimo-v2.6-pro` — Xiaomi: MiMo-V2.6-Pro — context 1048576
- `xiaomi/mimo-v2.6-pro-ultraspeed` — Xiaomi: MiMo-V2.6-Pro-UltraSpeed — context 1048576

### z-ai (21)
- `z-ai/glm-4.5-air` — Z.ai: GLM 4.5 Air — context 131072
- `z-ai/glm-4.6` — Z.ai: GLM 4.6 — context 200000
- `z-ai/glm-4.6v` — Z.ai: GLM 4.6V — context 131072
- `z-ai/glm-4.7` — Z.ai: GLM 4.7 — context 200000
- `z-ai/glm-4.7-flash` — Z.ai: GLM 4.7 Flash — context 200000
- `z-ai/glm-5` — Z.ai: GLM 5 — context 202752
- `z-ai/glm-5.1` — Z.ai: GLM 5.1 — context 202752
- `z-ai/glm-5.1:tee` — Z.ai: GLM 5.1 (TEE) — context 202752
- `z-ai/glm-5.2` — Z.ai: GLM 5.2 — context 1048576
- `z-ai/glm-5.3` — Z.ai: GLM 5.3 — context 1048576
- `z-ai/glm-5.3:batch` — Z.ai: GLM 5.3 (batch) — context 1048576
- `z-ai/glm-5.3:free` — Z.ai: GLM 5.3 (free) — context 1048576
- `z-ai/glm-5.3:tee` — Z.ai: GLM 5.3 (TEE) — context 1048576
- `z-ai/glm-5.3-flash` — Z.ai: GLM 5.3 Flash — context 1048576
- `z-ai/glm-5.3-flash:batch` — Z.ai: GLM 5.3 Flash (batch) — context 1048576
- `z-ai/glm-5.3-flash:tee` — Z.ai: GLM 5.3 Flash (TEE) — context 1048576
- `z-ai/glm-5.3-flashx` — Z.ai: GLM 5.3 FlashX — context 1048576
- `z-ai/glm-5.3-flashx-legal` — Z.ai: GLM 5.3 FlashX Legal — context 1048576
- `z-ai/glm-5.3-prime` — Z.ai: GLM 5.3 Prime — context 1000000
- `z-ai/glm-5.4` — Z.ai: GLM 5.4 — context 1048576
- `z-ai/glm-5v-turbo` — Z.ai: GLM 5V Turbo — context 202752

## Use in AgentBus

The cockpit requests a live list on access selection. With an OpenRouter key it uses `/v1/models/user`; without a key it uses `/v1/models`. It requests `supported_parameters=tools`, preserves exact IDs, and excludes any non-null `expiration_date`. This file is retained for evidence and regression work only.
