# OpenRouter tool-capable model catalog audit — 2026-12-24

Captured: `2026-12-24T10:33:46.9022017+00:00`

Source: [OpenRouter Models API](https://openrouter.ai/docs/api_reference/models), `GET /api/v1/models?supported_parameters=tools`.

**398 exact model IDs across 43 provider namespaces.**

OpenRouter is the authority for routable OpenRouter IDs. This snapshot contains one exact model ID per record, with provider name, display name, context, capabilities, modalities, pricing, and top-provider metadata as returned on the capture date. It does not use a curated or pinned model list.

The live app requests `/v1/models/user` when an OpenRouter key is configured, so workspace guardrails, provider preferences, and privacy settings are honored. Without a key it uses the public catalogue represented by this snapshot.

## aion-labs — 5 models

- `aion-labs/aion-2.0`
- `aion-labs/aion-3.0`
- `aion-labs/aion-3.0-mini`
- `aion-labs/aion-3.5`
- `aion-labs/aion-3.5-mini`

## amazon — 7 models

- `amazon/ergo-1.0`
- `amazon/ergo-1.0:batch`
- `amazon/ergo-1.0:tee`
- `amazon/nova-2-lite-v1`
- `amazon/nova-lite-v1`
- `amazon/nova-micro-v1`
- `amazon/nova-pro-v1`

## anthropic — 38 models

- `anthropic/claude-fable-5`
- `anthropic/claude-fable-5.1`
- `anthropic/claude-fable-5.1:batch`
- `anthropic/claude-fable-5.2`
- `anthropic/claude-fable-5.2:batch`
- `anthropic/claude-fable-5:batch`
- `anthropic/claude-haiku-4.5`
- `anthropic/claude-haiku-4.5:batch`
- `anthropic/claude-haiku-5.5`
- `anthropic/claude-haiku-5.5:batch`
- `anthropic/claude-mythos-5`
- `anthropic/claude-mythos-5.1`
- `anthropic/claude-mythos-5.2`
- `anthropic/claude-opus-4.1`
- `anthropic/claude-opus-4.1:batch`
- `anthropic/claude-opus-4.5`
- `anthropic/claude-opus-4.5:batch`
- `anthropic/claude-opus-4.6`
- `anthropic/claude-opus-4.6:batch`
- `anthropic/claude-opus-4.7`
- `anthropic/claude-opus-4.7:batch`
- `anthropic/claude-opus-4.8`
- `anthropic/claude-opus-4.8:batch`
- `anthropic/claude-opus-5`
- `anthropic/claude-opus-5.5`
- `anthropic/claude-opus-5.5:batch`
- `anthropic/claude-opus-5.6`
- `anthropic/claude-opus-5.6:batch`
- `anthropic/claude-opus-5:batch`
- `anthropic/claude-sonnet-4.5`
- `anthropic/claude-sonnet-4.6`
- `anthropic/claude-sonnet-4.6:batch`
- `anthropic/claude-sonnet-5`
- `anthropic/claude-sonnet-5.5`
- `anthropic/claude-sonnet-5.5:batch`
- `anthropic/claude-sonnet-5.6`
- `anthropic/claude-sonnet-5.6:batch`
- `anthropic/claude-sonnet-5:batch`

## baidu — 2 models

- `baidu/ernie-5.5-flash-preview`
- `baidu/ernie-light-dt-1.0-intl`

## bytedance-seed — 3 models

- `bytedance-seed/seed-2.0-lite`
- `bytedance-seed/seed-2.0-mini`
- `bytedance-seed/seed-2-1-turbo`

## cohere — 5 models

- `cohere/command-a`
- `cohere/command-a-plus`
- `cohere/command-r-08-2024`
- `cohere/command-r7b-12-2024`
- `cohere/command-r-plus-08-2024`

## deepseek — 21 models

- `deepseek/deepseek-chat`
- `deepseek/deepseek-chat-v3.1`
- `deepseek/deepseek-chat-v3-0324`
- `deepseek/deepseek-r1-0528`
- `deepseek/deepseek-v3.1-terminus`
- `deepseek/deepseek-v3.2`
- `deepseek/deepseek-v3.2-exp`
- `deepseek/deepseek-v4.1-flash`
- `deepseek/deepseek-v4.1-flash:batch`
- `deepseek/deepseek-v4.1-flash-1017`
- `deepseek/deepseek-v4.1-flash-1017:batch`
- `deepseek/deepseek-v4.1-flash-1017:tee`
- `deepseek/deepseek-v4.1-flash-1214`
- `deepseek/deepseek-v4.1-flash-1214:batch`
- `deepseek/deepseek-v4.1-flash-1214:tee`
- `deepseek/deepseek-v4-flash`
- `deepseek/deepseek-v4-flash-0731`
- `deepseek/deepseek-v4-flash-0731:batch`
- `deepseek/deepseek-v4-flash-vision-exp`
- `deepseek/deepseek-v4-pro`
- `deepseek/deepseek-v4-pro-0813`

## elorian — 1 models

- `elorian/glimpse`

## fireworks — 1 models

- `fireworks/ember-1`

## google — 43 models

- `google/gemini-2.5-flash-lite`
- `google/gemini-2.5-pro-preview`
- `google/gemini-3.1-flash-lite`
- `google/gemini-3.1-flash-lite:batch`
- `google/gemini-3.1-flash-lite-preview`
- `google/gemini-3.1-pro-preview`
- `google/gemini-3.1-pro-preview:batch`
- `google/gemini-3.1-pro-preview-customtools`
- `google/gemini-3.5-flash`
- `google/gemini-3.5-flash:batch`
- `google/gemini-3.5-flash-lite`
- `google/gemini-3.5-flash-lite:batch`
- `google/gemini-3.6-flash`
- `google/gemini-3.6-flash:batch`
- `google/gemini-3.7-flash`
- `google/gemini-3.7-flash:batch`
- `google/gemini-3.8-flash`
- `google/gemini-3.8-flash:batch`
- `google/gemini-3-flash-preview`
- `google/gemini-3-flash-preview:batch`
- `google/gemini-3-pro-image`
- `google/gemini-4-argon`
- `google/gemini-4-argon:batch`
- `google/gemini-4-carbon`
- `google/gemini-4-carbon:batch`
- `google/gemini-4-hydrogen`
- `google/gemini-4-hydrogen:batch`
- `google/gemini-4-neon`
- `google/gemini-4-neon:batch`
- `google/gemini-helium`
- `google/gemini-helium:batch`
- `google/gemini-nano-banana-2.1`
- `google/gemini-nano-banana-2.1:batch`
- `google/gemini-nano-banana-3`
- `google/gemini-nano-banana-3:batch`
- `google/gemma-3-12b-it`
- `google/gemma-3-27b-it`
- `google/gemma-4-26b-a4b-it`
- `google/gemma-4-26b-a4b-it:free`
- `google/gemma-4-26b-a4b-it:tee`
- `google/gemma-4-31b-it`
- `google/gemma-4-31b-it:free`
- `google/gemma-4-31b-it:tee`

## ibm-granite — 1 models

- `ibm-granite/granite-4.2-8b`

## inclusionai — 4 models

- `inclusionai/ling-3.1-flash`
- `inclusionai/ling-3.2-air`
- `inclusionai/ling-3.2-flash`
- `inclusionai/lingsante-3.1-air-vl`

## kt — 1 models

- `kt/midm-k-3.0-pro`

## liquid — 3 models

- `liquid/lfm-2.5-24b-a2b`
- `liquid/lfm-3-1.7b`
- `liquid/lfm-3-1.7b:free`

## meta — 10 models

- `meta/muse-ember`
- `meta/muse-ember-1.1`
- `meta/muse-glimmer-1.5`
- `meta/muse-glimmer-30b`
- `meta/muse-glimmer-30b:batch`
- `meta/muse-spark-1.1`
- `meta/muse-spark-1.2`
- `meta/muse-spark-1.3`
- `meta/muse-spark-open`
- `meta/muse-wonder`

## meta-llama — 5 models

- `meta-llama/llama-3.1-70b-instruct`
- `meta-llama/llama-3.1-8b-instruct`
- `meta-llama/llama-3.3-70b-instruct`
- `meta-llama/llama-4-maverick`
- `meta-llama/llama-4-scout`

## minimax — 6 models

- `minimax/minimax-m2.5`
- `minimax/minimax-m2.7`
- `minimax/minimax-m3`
- `minimax/minimax-m3.1-flash`
- `minimax/minimax-m3:batch`
- `minimax/minimax-m4`

## mistralai — 19 models

- `mistralai/codestral-2508`
- `mistralai/codestral-2508:batch`
- `mistralai/ministral-14b-2512`
- `mistralai/ministral-3b-2512`
- `mistralai/ministral-8b-2512`
- `mistralai/ministral-8b-2512:batch`
- `mistralai/mistral-5-flash`
- `mistralai/mistral-5-nano`
- `mistralai/mistral-large-2512`
- `mistralai/mistral-large-2512:batch`
- `mistralai/mistral-large-4-0`
- `mistralai/mistral-medium-3-5`
- `mistralai/mistral-medium-3-5:batch`
- `mistralai/mistral-nemo`
- `mistralai/mistral-small-2603`
- `mistralai/mistral-small-2603:batch`
- `mistralai/mistral-small-3.1-24b-instruct`
- `mistralai/mistral-small-3.2-24b-instruct`
- `mistralai/voxtral-small-24b-2507`

## moonshotai — 9 models

- `moonshotai/kimi-k2.5`
- `moonshotai/kimi-k2.6`
- `moonshotai/kimi-k2.7-code`
- `moonshotai/kimi-k3`
- `moonshotai/kimi-k3.1-pro`
- `moonshotai/kimi-k3.1-pro:batch`
- `moonshotai/kimi-k3.1-pro:tee`
- `moonshotai/kimi-k3:batch`
- `moonshotai/kimi-k3:tee`

## motif-technologies — 1 models

- `motif-technologies/motif-3`

## nex-agi — 1 models

- `nex-agi/nex-ic`

## nvidia — 8 models

- `nvidia/nemotron-3.5-lightning`
- `nvidia/nemotron-3.5-lightning:free`
- `nvidia/nemotron-3.5-super-vl`
- `nvidia/nemotron-3.5-super-vl:free`
- `nvidia/nemotron-3-nano-omni-30b-a3b-reasoning:free`
- `nvidia/nemotron-3-super-120b-a12b`
- `nvidia/nemotron-3-ultra-550b-a55b`
- `nvidia/nemotron-3-ultra-550b-a55b:free`

## openai — 91 models

- `openai/gpt-4.1`
- `openai/gpt-4.1:batch`
- `openai/gpt-4.1-mini`
- `openai/gpt-4.1-mini:batch`
- `openai/gpt-4.1-nano`
- `openai/gpt-4o`
- `openai/gpt-4o:batch`
- `openai/gpt-4o-2024-05-13`
- `openai/gpt-4o-2024-08-06`
- `openai/gpt-4o-2024-11-20`
- `openai/gpt-4o-mini`
- `openai/gpt-4o-mini:batch`
- `openai/gpt-4o-mini-2024-07-18`
- `openai/gpt-5`
- `openai/gpt-5.1`
- `openai/gpt-5.1:batch`
- `openai/gpt-5.1-codex`
- `openai/gpt-5.1-codex-max`
- `openai/gpt-5.1-codex-mini`
- `openai/gpt-5.2`
- `openai/gpt-5.2:batch`
- `openai/gpt-5.2-chat`
- `openai/gpt-5.2-codex`
- `openai/gpt-5.2-pro`
- `openai/gpt-5.2-pro:batch`
- `openai/gpt-5.3-codex`
- `openai/gpt-5.4`
- `openai/gpt-5.4:batch`
- `openai/gpt-5.4-mini`
- `openai/gpt-5.4-mini:batch`
- `openai/gpt-5.4-nano`
- `openai/gpt-5.4-nano:batch`
- `openai/gpt-5.4-pro`
- `openai/gpt-5.4-pro:batch`
- `openai/gpt-5.5`
- `openai/gpt-5.5:batch`
- `openai/gpt-5.5-pro`
- `openai/gpt-5.5-pro:batch`
- `openai/gpt-5.6-cyber`
- `openai/gpt-5.6-luna`
- `openai/gpt-5.6-luna:batch`
- `openai/gpt-5.6-luna-pro`
- `openai/gpt-5.6-luna-pro:batch`
- `openai/gpt-5.6-sol`
- `openai/gpt-5.6-sol:batch`
- `openai/gpt-5.6-sol-pro`
- `openai/gpt-5.6-sol-pro:batch`
- `openai/gpt-5.6-terra`
- `openai/gpt-5.6-terra:batch`
- `openai/gpt-5.6-terra-pro`
- `openai/gpt-5.6-terra-pro:batch`
- `openai/gpt-5-mini`
- `openai/gpt-5-nano`
- `openai/gpt-6.1-sol`
- `openai/gpt-6.1-sol:batch`
- `openai/gpt-6.1-sol-pro`
- `openai/gpt-6.1-sol-pro:batch`
- `openai/gpt-6.1-terra`
- `openai/gpt-6.1-terra:batch`
- `openai/gpt-6.1-terra-pro`
- `openai/gpt-6.1-terra-pro:batch`
- `openai/gpt-6.2-astra`
- `openai/gpt-6.2-astra:batch`
- `openai/gpt-6.2-astra-pro`
- `openai/gpt-6.2-astra-pro:batch`
- `openai/gpt-6.2-sol`
- `openai/gpt-6.2-sol:batch`
- `openai/gpt-6.2-sol-pro`
- `openai/gpt-6.2-sol-pro:batch`
- `openai/gpt-6.3-astra`
- `openai/gpt-6.3-astra:batch`
- `openai/gpt-6-astra`
- `openai/gpt-6-astra:batch`
- `openai/gpt-6-astra-pro`
- `openai/gpt-6-astra-pro:batch`
- `openai/gpt-6-luna`
- `openai/gpt-6-luna:batch`
- `openai/gpt-6-luna-pro`
- `openai/gpt-6-luna-pro:batch`
- `openai/gpt-6-sol`
- `openai/gpt-6-sol:batch`
- `openai/gpt-6-sol-pro`
- `openai/gpt-6-sol-pro:batch`
- `openai/gpt-audio`
- `openai/gpt-audio-mini`
- `openai/gpt-chat-latest`
- `openai/gpt-oss-120b`
- `openai/gpt-oss-120b:batch`
- `openai/gpt-oss-20b`
- `openai/gpt-oss-20b:batch`
- `openai/gpt-oss-safeguard-20b`

## particle-ai — 2 models

- `particle-ai/particle-1`
- `particle-ai/particle-1:free`

## perceptron — 1 models

- `perceptron/perceptron-mk1.5`

## prime-intellect — 2 models

- `prime-intellect/intellect-4`
- `prime-intellect/intellect-4:free`

## prism-ml — 2 models

- `prism-ml/ternary-bonsai-2-27b`
- `prism-ml/ternary-bonsai-2-9b`

## qwen — 46 models

- `qwen/qwen-2.5-72b-instruct`
- `qwen/qwen3.5-122b-a10b`
- `qwen/qwen3.5-27b`
- `qwen/qwen3.5-27b:tee`
- `qwen/qwen3.5-35b-a3b`
- `qwen/qwen3.5-397b-a17b`
- `qwen/qwen3.5-9b`
- `qwen/qwen3.5-flash-02-23`
- `qwen/qwen3.5-plus-02-15`
- `qwen/qwen3.5-plus-20260420`
- `qwen/qwen3.6-27b`
- `qwen/qwen3.6-27b:tee`
- `qwen/qwen3.6-35b-a3b`
- `qwen/qwen3.6-flash`
- `qwen/qwen3.6-plus`
- `qwen/qwen3.7-flash`
- `qwen/qwen3.7-max`
- `qwen/qwen3.7-plus`
- `qwen/qwen3.7-plus:batch`
- `qwen/qwen3.8-2.4t-a95b`
- `qwen/qwen3.8-27b`
- `qwen/qwen3.8-27b:batch`
- `qwen/qwen3.8-27b:tee`
- `qwen/qwen3.8-flash`
- `qwen/qwen3.8-max-0902`
- `qwen/qwen3.8-max-0902:batch`
- `qwen/qwen3.8-max-prime`
- `qwen/qwen3.8-omni-flash`
- `qwen/qwen3-14b`
- `qwen/qwen3-235b-a22b-2507`
- `qwen/qwen3-30b-a3b`
- `qwen/qwen3-30b-a3b-instruct-2507`
- `qwen/qwen3-32b`
- `qwen/qwen3-coder`
- `qwen/qwen3-coder-30b-a3b-instruct`
- `qwen/qwen3-coder-flash`
- `qwen/qwen3-coder-next`
- `qwen/qwen3-next-80b-a3b-instruct`
- `qwen/qwen3-vl-235b-a22b-instruct`
- `qwen/qwen3-vl-30b-a3b-instruct`
- `qwen/qwen3-vl-8b-instruct`
- `qwen/qwen4-35b-a3b`
- `qwen/qwen4-35b-a3b:batch`
- `qwen/qwen4-35b-a3b:tee`
- `qwen/qwen4-max`
- `qwen/qwen-plus`

## radixark — 1 models

- `radixark/daisyrose-27b`

## recursive — 1 models

- `recursive/flint-v1.1:free`

## reflection — 1 models

- `reflection/beam-1.0-501b-a23b`

## rekaai — 1 models

- `rekaai/reka-edge`

## relace — 1 models

- `relace/relace-search`

## sakana — 4 models

- `sakana/fugu-max`
- `sakana/fugu-ultra`
- `sakana/fugu-ultra-v2`
- `sakana/sakana-namazu`

## scaledown — 2 models

- `scaledown/toolcall:free`
- `scaledown/toolcall-fast`

## stepfun — 2 models

- `stepfun/step-3.7-flash`
- `stepfun/step-5`

## subquadratic — 1 models

- `subquadratic/subq-savant-1.5`

## tencent — 3 models

- `tencent/hy4`
- `tencent/hy4.1-flash`
- `tencent/hy4-flash`

## thinkingmachines — 7 models

- `thinkingmachines/inkling`
- `thinkingmachines/inkling-2-mini`
- `thinkingmachines/inkling-2-mini:tee`
- `thinkingmachines/inkling-2-small`
- `thinkingmachines/inkling-2-small:tee`
- `thinkingmachines/inkling-small`
- `thinkingmachines/inkling-small:batch`

## upstage — 3 models

- `upstage/solar-mini-4-5`
- `upstage/solar-pro4`
- `upstage/solar-pro-4-contributor`

## x-ai — 8 models

- `x-ai/grok-4.20`
- `x-ai/grok-4.3`
- `x-ai/grok-4.3:batch`
- `x-ai/grok-4.5`
- `x-ai/grok-4.6`
- `x-ai/grok-4.6:batch`
- `x-ai/grok-4.7`
- `x-ai/grok-4.7:batch`

## xiaomi — 4 models

- `xiaomi/mimo-v2.6-flash`
- `xiaomi/mimo-v2.6-flash-mopd`
- `xiaomi/mimo-v2.6-pro`
- `xiaomi/mimo-v2.6-pro-ultraspeed`

## z-ai — 21 models

- `z-ai/glm-4.5-air`
- `z-ai/glm-4.6`
- `z-ai/glm-4.6v`
- `z-ai/glm-4.7`
- `z-ai/glm-4.7-flash`
- `z-ai/glm-5`
- `z-ai/glm-5.1`
- `z-ai/glm-5.1:tee`
- `z-ai/glm-5.2`
- `z-ai/glm-5.3`
- `z-ai/glm-5.3:batch`
- `z-ai/glm-5.3:free`
- `z-ai/glm-5.3:tee`
- `z-ai/glm-5.3-flash`
- `z-ai/glm-5.3-flash:batch`
- `z-ai/glm-5.3-flash:tee`
- `z-ai/glm-5.3-flashx`
- `z-ai/glm-5.3-flashx-legal`
- `z-ai/glm-5.3-prime`
- `z-ai/glm-5.4`
- `z-ai/glm-5v-turbo`
