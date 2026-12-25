# OpenRouter route-by-route host matrix — 2026-12-24

Every exact route ID in the public tool-capable inventory is listed below. `expiration_date` is the route-owned field from OpenRouter’s Models API. Endpoint providers and upstream model identifiers come from the exact route Endpoints API. A failed lookup is `UNRESOLVED`; it is not a retirement claim.

- Inventory source: [`openrouter-tool-models-live-2026-12-24.json`](openrouter-tool-models-live-2026-12-24.json) (398 exact routes).
- Endpoint source: [`openrouter-endpoint-hosts-live-2026-12-24.json`](openrouter-endpoint-hosts-live-2026-12-24.json) (395 successful route lookups; 3 failed; 92 unique `provider_name` values).
- Point-in-time endpoint API observation; host availability can change. Do not apply a publisher lifecycle based only on the first part of a route ID.

| Exact route ID | OpenRouter `expiration_date` | Endpoint `provider_name` values | Exact upstream endpoint model IDs | Endpoint status values | Lookup |
|---|---|---|---|---|---|
| tencent/hy4.1-flash | — | DeepInfra, Tencent | — | 0 | 200 |
| anthropic/claude-opus-5.6 | — | Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-opus-5.6:batch | — | Anthropic | — | 0 | 200 |
| anthropic/claude-sonnet-5.6 | — | Amazon Bedrock, Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-sonnet-5.6:batch | — | Anthropic | — | 0 | 200 |
| subquadratic/subq-savant-1.5 | — | Subquadratic | — | 0 | 200 |
| prime-intellect/intellect-4 | — | PrimeIntellect | — | 0 | 200 |
| prime-intellect/intellect-4:free | — | PrimeIntellect | — | 0 | 200 |
| meta/muse-glimmer-1.5 | — | DeepInfra, Inworld, Io Net, PrimeIntellect | — | 0 | 200 |
| google/gemini-helium | — | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-helium:batch | — | Google | — | 0 | 200 |
| mistralai/mistral-5-flash | — | Mistral | — | 0 | 200 |
| mistralai/mistral-5-nano | — | Mistral | — | 0 | 200 |
| nex-agi/nex-ic | — | Nex AGI | — | 0 | 200 |
| scaledown/toolcall-fast | — | ScaleDown | — | 0 | 200 |
| deepseek/deepseek-v4.1-flash-1214 | — | Alchemy, Alibaba, Anyscale, BaseTen, Chutes, Cloudflare, Cohere, CoreWeave, Crusoe, DeepInfra, DeepSeek, DekaLLM, DigitalOcean, Doubleword, Featherless, Fireworks, Friendli, Hyperbolic, Inceptron, Inferact vLLM, InferenceNet, Inworld, Ionstream, Krea, Makora, Modal, ModelRun, Morph, Nex AGI, Ornn, Parasail, Pareto Inference, Particle AI, Pearl Research, Perplexity, PrimaLabs, PrimeIntellect, Reka, Relace, River, Sail Research, SiliconFlow, StepFun, StreamLake, Tenstorrent, Together, Venice, Wafer | — | -5, 0 | 200 |
| deepseek/deepseek-v4.1-flash-1214:batch | — | Morph, Sail Research | — | 0 | 200 |
| deepseek/deepseek-v4.1-flash-1214:tee | — | Chutes, Confidential AI, Tinfoil | — | 0 | 200 |
| openai/gpt-6.3-astra | — | Amazon Bedrock, Azure, Google, OpenAI | — | 0 | 200 |
| openai/gpt-6.3-astra:batch | — | OpenAI | — | 0 | 200 |
| google/gemini-nano-banana-3 | — | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-nano-banana-3:batch | — | Google AI Studio | — | 0 | 200 |
| meta/muse-ember-1.1 | — | Azure, Google, Meta | — | -5, 0 | 200 |
| qwen/qwen4-35b-a3b | — | AkashML, Alibaba, Chutes, CoreWeave, Darkbloom, DeepInfra, DekaLLM, Featherless, Inworld, Io Net, Modal, Morph, NextBit, Pearl Research, PrimeIntellect, Venice | — | 0 | 200 |
| qwen/qwen4-35b-a3b:batch | — | Morph | — | 0 | 200 |
| qwen/qwen4-35b-a3b:tee | — | Chutes, Cohere | — | 0 | 200 |
| minimax/minimax-m4 | — | Fireworks, Minimax, Modal | — | 0 | 200 |
| recursive/flint-v1.1:free | — | Recursive | — | 0 | 200 |
| z-ai/glm-5.4 | — | Alibaba, Amazon Bedrock, BaseTen, Crusoe, DeepInfra, Friendli, Inferact vLLM, InferenceNet, Inworld, Mistral, Modal, Morph, Nebius, Nex AGI, Parasail, PrimaLabs, PrimeIntellect, Thinking Machines, Wafer, Z.AI | — | 0 | 200 |
| amazon/ergo-1.0 | — | AkashML, Amazon Bedrock, Chutes, Doubleword, InferenceNet, Morph, PrimaLabs, Reka, Wafer | — | 0 | 200 |
| amazon/ergo-1.0:batch | — | Morph | — | 0 | 200 |
| amazon/ergo-1.0:tee | — | Chutes | — | 0 | 200 |
| scaledown/toolcall:free | — | ScaleDown | — | -2 | 200 |
| stepfun/step-5 | — | StepFun, Together | — | 0 | 200 |
| inclusionai/lingsante-3.1-air-vl | 2027-01-10 | DeepInfra | — | 0 | 200 |
| inclusionai/ling-3.2-air | — | Featherless | — | 0 | 200 |
| upstage/solar-mini-4-5 | — | Upstage | — | 0 | 200 |
| upstage/solar-pro-4-contributor | — | Upstage | — | 0 | 200 |
| xiaomi/mimo-v2.6-flash-mopd | — | Featherless | — | 0 | 200 |
| thinkingmachines/inkling-2-mini | — | Chutes, Darkbloom, DeepInfra, Inferact vLLM, Inworld, Io Net, NextBit, PrimeIntellect | — | 0 | 200 |
| thinkingmachines/inkling-2-mini:tee | — | Chutes | — | 0 | 200 |
| radixark/daisyrose-27b | — | DeepInfra | — | 0 | 200 |
| google/gemini-4-neon | — | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-4-neon:batch | — | Google | — | 0 | 200 |
| openai/gpt-6.2-astra-pro | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-6.2-astra-pro:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-6.2-astra | — | Amazon Bedrock, Azure, Google, OpenAI | — | 0 | 200 |
| openai/gpt-6.2-astra:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-6.2-sol-pro | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-6.2-sol-pro:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-6.2-sol | — | Amazon Bedrock, Azure, Google, OpenAI | — | 0 | 200 |
| openai/gpt-6.2-sol:batch | — | OpenAI | — | 0 | 200 |
| tencent/hy4-flash | — | DeepInfra, Featherless, Fireworks, Pearl Research | — | 0 | 200 |
| qwen/qwen4-max | — | Alibaba | — | 0 | 200 |
| inclusionai/ling-3.2-flash | — | DeepInfra | — | 0 | 200 |
| google/gemini-4-hydrogen | — | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-4-hydrogen:batch | — | Google | — | 0 | 200 |
| baidu/ernie-5.5-flash-preview | — | Baidu | — | 0 | 200 |
| baidu/ernie-light-dt-1.0-intl | — | Baidu | — | 0 | 200 |
| google/gemini-4-carbon | — | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-4-carbon:batch | — | Google | — | 0 | 200 |
| thinkingmachines/inkling-2-small | — | Cerebras, Cloudflare, DeepInfra, DigitalOcean, Fireworks, Modal, Nebius, PrimeIntellect, Reka, Together | — | 0 | 200 |
| thinkingmachines/inkling-2-small:tee | — | Tinfoil | — | 0 | 200 |
| anthropic/claude-fable-5.2 | — | Anthropic, Azure, Google | — | 0 | 200 |
| anthropic/claude-fable-5.2:batch | — | Anthropic | — | 0 | 200 |
| meta/muse-ember | — | Google, Meta | — | 0 | 200 |
| anthropic/claude-mythos-5.2 | — | — | — | — | 200 |
| liquid/lfm-3-1.7b | — | Liquid | — | 0 | 200 |
| liquid/lfm-3-1.7b:free | — | Liquid | — | 0 | 200 |
| kt/midm-k-3.0-pro | — | KT | — | 0 | 200 |
| tencent/hy4 | — | DeepInfra, Tencent, Together, Venice | — | 0 | 200 |
| motif-technologies/motif-3 | — | KT | — | 0 | 200 |
| z-ai/glm-5.3-flashx-legal | — | Z.AI | — | 0 | 200 |
| openai/gpt-5.6-cyber | — | — | — | — | HTTPError: 404 Client Error: Not Found for url: https://openrouter.ai/api/v1/models/openai/gpt-5.6-cyber/endpoints |
| anthropic/claude-mythos-5 | — | — | — | — | 200 |
| anthropic/claude-mythos-5.1 | — | — | — | — | 200 |
| particle-ai/particle-1 | — | Particle AI | — | 0 | 200 |
| particle-ai/particle-1:free | — | Particle AI | — | 0 | 200 |
| openai/gpt-6.1-terra-pro | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-6.1-terra-pro:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-6.1-terra | — | Azure, Google, OpenAI | — | 0 | 200 |
| openai/gpt-6.1-terra:batch | — | OpenAI | — | 0 | 200 |
| moonshotai/kimi-k3.1-pro | — | AkashML, Alibaba, Amazon Bedrock, Azure, BaseTen, DeepInfra, DigitalOcean, Doubleword, Featherless, Fireworks, InferenceNet, Io Net, KT, Modal, Moonshot AI, Morph, Nebius, Nex AGI, Ornn, Parasail, Particle AI, PrimaLabs, Reka, Relace, River, Sail Research, Thinking Machines, Together, Wafer | — | 0 | 200 |
| moonshotai/kimi-k3.1-pro:batch | — | Morph, Sail Research | — | 0 | 200 |
| moonshotai/kimi-k3.1-pro:tee | — | Tinfoil | — | 0 | 200 |
| minimax/minimax-m3.1-flash | — | DigitalOcean, Doubleword, Fireworks, InferenceNet, Inworld, Minimax, ModelRun, Parasail, SambaNova, Together, Venice | — | 0 | 200 |
| deepseek/deepseek-v4.1-flash-1017 | — | Alibaba, Ambient, Anyscale, Baidu, BaseTen, Cloudflare, Cohere, CoreWeave, Crusoe, DeepInfra, DigitalOcean, Doubleword, Fireworks, Google, Hyperbolic, Inceptron, InferenceNet, Inworld, Makora, Mistral, Modal, ModelRun, Near AI, Nebius, Parasail, Particle AI, Pearl Research, PrimaLabs, PrimeIntellect, Reka, Relace, River, Sail Research, SiliconFlow, StepFun, StreamLake, Tenstorrent, Together, Venice, Wafer | — | 0 | 200 |
| deepseek/deepseek-v4.1-flash-1017:batch | — | Ambient, Sail Research, Together | — | 0 | 200 |
| deepseek/deepseek-v4.1-flash-1017:tee | — | Confidential AI, Near AI | — | 0 | 200 |
| elorian/glimpse | — | Together | — | 0 | 200 |
| reflection/beam-1.0-501b-a23b | — | BaseTen, CoreWeave, DigitalOcean, Nebius, Reflection, Together | — | 0 | 200 |
| prism-ml/ternary-bonsai-2-9b | — | Darkbloom | — | 0 | 200 |
| meta/muse-spark-open | — | BaseTen, Fireworks, Modal, Nebius, Together | — | 0 | 200 |
| nvidia/nemotron-3.5-super-vl | — | BaseTen, CoreWeave, Crusoe, Darkbloom, DeepInfra, Nebius, PrimaLabs, River, Together | — | 0 | 200 |
| nvidia/nemotron-3.5-super-vl:free | — | Nvidia | — | -2 | 200 |
| liquid/lfm-2.5-24b-a2b | — | Liquid | — | 0 | 200 |
| google/gemini-4-argon | — | Google | — | 0 | 200 |
| google/gemini-4-argon:batch | — | Google | — | 0 | 200 |
| meta/muse-wonder | — | Azure, Google, Meta | — | 0 | 200 |
| anthropic/claude-haiku-5.5 | — | Amazon Bedrock, Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-haiku-5.5:batch | — | Anthropic | — | 0 | 200 |
| google/gemini-nano-banana-2.1 | — | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-nano-banana-2.1:batch | — | Google AI Studio | — | 0 | 200 |
| mistralai/mistral-large-4-0 | — | Mistral | — | 0 | 200 |
| inclusionai/ling-3.1-flash | — | Ant Digital | — | 0 | 200 |
| openai/gpt-6.1-sol-pro | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-6.1-sol-pro:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-6.1-sol | — | Amazon Bedrock, Azure, OpenAI | — | 0 | 200 |
| openai/gpt-6.1-sol:batch | — | OpenAI | — | 0 | 200 |
| anthropic/claude-sonnet-5.5 | — | Amazon Bedrock, Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-sonnet-5.5:batch | — | Anthropic | — | 0 | 200 |
| perceptron/perceptron-mk1.5 | — | Perceptron | — | 0 | 200 |
| fireworks/ember-1 | 2027-01-19 | Fireworks | — | 0 | 200 |
| z-ai/glm-5.3-prime | — | Alibaba | — | 0 | 200 |
| qwen/qwen3.8-max-prime | — | Alibaba | — | 0 | 200 |
| aion-labs/aion-3.5-mini | — | AionLabs | — | 0 | 200 |
| aion-labs/aion-3.5 | — | AionLabs | — | 0 | 200 |
| cohere/command-a-plus | — | Cohere | — | 0 | 200 |
| openai/gpt-6-luna-pro | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-6-luna-pro:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-6-luna | — | Amazon Bedrock, Azure, Google, OpenAI | — | 0 | 200 |
| openai/gpt-6-luna:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-6-sol-pro | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-6-sol-pro:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-6-sol | — | Amazon Bedrock, Azure, OpenAI | — | 0 | 200 |
| openai/gpt-6-sol:batch | — | OpenAI | — | 0 | 200 |
| anthropic/claude-opus-5.5 | — | Amazon Bedrock, Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-opus-5.5:batch | — | Anthropic | — | 0 | 200 |
| xiaomi/mimo-v2.6-pro-ultraspeed | — | Xiaomi | — | 0 | 200 |
| xiaomi/mimo-v2.6-flash | — | DeepInfra, Featherless, Inworld, Venice, Xiaomi | — | 0 | 200 |
| xiaomi/mimo-v2.6-pro | — | DeepInfra, Inworld, PrimaLabs, Xiaomi | — | 0 | 200 |
| x-ai/grok-4.7 | — | Amazon Bedrock, Google, xAI | — | 0 | 200 |
| x-ai/grok-4.7:batch | — | xAI | — | 0 | 200 |
| qwen/qwen3.8-omni-flash | — | Alibaba | — | 0 | 200 |
| prism-ml/ternary-bonsai-2-27b | — | Darkbloom | — | 0 | 200 |
| z-ai/glm-5.3-flashx | — | Z.AI | — | 0 | 200 |
| sakana/fugu-ultra-v2 | — | Sakana AI | — | 0 | 200 |
| sakana/fugu-max | — | Sakana AI | — | 0 | 200 |
| deepseek/deepseek-v4.1-flash | — | Alibaba, BaseTen, Cohere, CoreWeave, Crusoe, DeepInfra, DigitalOcean, Fireworks, Google, InferenceNet, Modal, Parasail, Reka, Relace, River, SiliconFlow, Together, Wafer | — | 0 | 200 |
| deepseek/deepseek-v4.1-flash:batch | — | DeepInfra, Sail Research, Together | — | 0 | 200 |
| openai/gpt-6-astra | — | Amazon Bedrock, Azure, OpenAI | — | 0 | 200 |
| openai/gpt-6-astra:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-6-astra-pro | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-6-astra-pro:batch | — | OpenAI | — | 0 | 200 |
| qwen/qwen3.8-max-0902 | — | Alibaba | — | 0 | 200 |
| qwen/qwen3.8-max-0902:batch | — | Alibaba | — | 0 | 200 |
| meta/muse-spark-1.3 | — | Azure, Google, Meta | — | -2, 0 | 200 |
| google/gemini-3.8-flash | — | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-3.8-flash:batch | — | Google | — | 0 | 200 |
| anthropic/claude-fable-5.1 | — | Anthropic, Azure, Google | — | 0 | 200 |
| anthropic/claude-fable-5.1:batch | — | Anthropic | — | 0 | 200 |
| ibm-granite/granite-4.2-8b | — | CoreWeave | — | 0 | 200 |
| qwen/qwen3.8-flash | — | Alibaba | — | 0 | 200 |
| z-ai/glm-5.3-flash | — | Baidu, BaseTen, Cohere, CoreWeave, Crusoe, DeepInfra, DekaLLM, DigitalOcean, Doubleword, Fireworks, Friendli, Hyperbolic, Inceptron, InferenceNet, Inworld, Ionstream, KT, Makora, Mistral, Modal, ModelRun, Near AI, Nebius, Parasail, Pareto Inference, Particle AI, Pearl Research, Reka, River, Sail Research, SiliconFlow, StreamLake, Together, Wafer, Z.AI | — | -2, 0 | 200 |
| z-ai/glm-5.3-flash:batch | — | DeepInfra, Sail Research, Together | — | 0 | 200 |
| z-ai/glm-5.3-flash:tee | — | Near AI | — | 0 | 200 |
| deepseek/deepseek-v4-flash-vision-exp | — | DeepInfra | — | 0 | 200 |
| z-ai/glm-5.3 | — | AkashML, Alibaba, Amazon Bedrock, BaseTen, Cloudflare, Cohere, CoreWeave, Decart, DeepInfra, DigitalOcean, Doubleword, Fireworks, Friendli, Inceptron, InferenceNet, Mistral, Modal, ModelRun, Nebius, Parasail, Pearl Research, Reka, Relace, Sail Research, SambaNova, SiliconFlow, Tenstorrent, Together, Wafer, Z.AI | — | -5, 0 | 200 |
| z-ai/glm-5.3:batch | — | DeepInfra, Together | — | 0 | 200 |
| z-ai/glm-5.3:free | — | Decart | — | 0 | 200 |
| z-ai/glm-5.3:tee | — | Tinfoil | — | 0 | 200 |
| qwen/qwen3.8-27b | — | AkashML, Alibaba, Cerebras, Chutes, Cloudflare, CoreWeave, Crusoe, Darkbloom, DeepInfra, Inferact vLLM, Modal, ModelRun, Near AI, Nebius, Parasail, PrimeIntellect, Reka, River, SiliconFlow, StreamLake, Tenstorrent, Wafer | — | 0 | 200 |
| qwen/qwen3.8-27b:batch | — | DeepInfra | — | 0 | 200 |
| qwen/qwen3.8-27b:tee | — | Chutes, Cohere | — | 0 | 200 |
| google/gemini-3.7-flash | 2027-01-28 | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-3.7-flash:batch | 2027-01-28 | Google | — | 0 | 200 |
| bytedance-seed/seed-2-1-turbo | — | Seed | — | 0 | 200 |
| qwen/qwen3.8-2.4t-a95b | 2027-01-19 | Alibaba, Fireworks, Modal | — | 0 | 200 |
| deepseek/deepseek-v4-pro-0813 | — | Alibaba, Baidu, BaseTen, CoreWeave, DeepInfra, DeepSeek, DigitalOcean, Inworld, Nebius, Parasail, Pearl Research, SiliconFlow, Wafer | — | 0 | 200 |
| x-ai/grok-4.6 | — | xAI | — | 0 | 200 |
| x-ai/grok-4.6:batch | — | xAI | — | 0 | 200 |
| nvidia/nemotron-3.5-lightning | — | CoreWeave, Darkbloom, DeepInfra, Fireworks | — | 0 | 200 |
| nvidia/nemotron-3.5-lightning:free | — | Nvidia | — | 0 | 200 |
| sakana/sakana-namazu | — | Sakana AI | — | 0 | 200 |
| upstage/solar-pro4 | — | KT, Upstage | — | 0 | 200 |
| meta/muse-glimmer-30b | — | DeepInfra, Together | — | 0 | 200 |
| meta/muse-glimmer-30b:batch | — | DeepInfra | — | 0 | 200 |
| meta/muse-spark-1.2 | — | Meta | — | 0 | 200 |
| deepseek/deepseek-v4-flash-0731 | — | Alibaba, BaseTen, Cohere, CoreWeave, DeepInfra, Doubleword, Inworld, Parasail, Relace, Sail Research, SiliconFlow, StreamLake, Wafer | — | 0 | 200 |
| deepseek/deepseek-v4-flash-0731:batch | — | DeepInfra | — | 0 | 200 |
| thinkingmachines/inkling-small | 2026-12-24 | — | — | — | HTTPError: 404 Client Error: Not Found for url: https://openrouter.ai/api/v1/models/thinkingmachines/inkling-small/endpoints |
| thinkingmachines/inkling-small:batch | — | DeepInfra | — | 0 | 200 |
| qwen/qwen3.7-flash | — | Alibaba | — | 0 | 200 |
| anthropic/claude-opus-5 | — | Amazon Bedrock, Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-opus-5:batch | — | Anthropic | — | 0 | 200 |
| google/gemini-3.6-flash | 2027-01-28 | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-3.6-flash:batch | 2027-01-28 | Google | — | 0 | 200 |
| google/gemini-3.5-flash-lite | — | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-3.5-flash-lite:batch | — | Google | — | 0 | 200 |
| thinkingmachines/inkling | — | Modal | — | 0 | 200 |
| moonshotai/kimi-k3 | — | Alibaba, Amazon Bedrock, BaseTen, Chutes, DeepInfra, DigitalOcean, Fireworks, Inferact vLLM, InferenceNet, KT, Modal, Moonshot AI, Nebius, Parasail, Particle AI, River, Sail Research, Together, Wafer | — | -2, 0 | 200 |
| moonshotai/kimi-k3:batch | — | DeepInfra | — | 0 | 200 |
| moonshotai/kimi-k3:tee | — | Chutes | — | 0 | 200 |
| meta/muse-spark-1.1 | — | Meta | — | 0 | 200 |
| openai/gpt-5.6-luna-pro | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.6-luna-pro:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-5.6-luna | — | Amazon Bedrock, Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.6-luna:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-5.6-terra-pro | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.6-terra-pro:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-5.6-terra | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.6-terra:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-5.6-sol-pro | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.6-sol-pro:batch | — | OpenAI | — | 0 | 200 |
| openai/gpt-5.6-sol | — | Amazon Bedrock, Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.6-sol:batch | — | OpenAI | — | 0 | 200 |
| x-ai/grok-4.5 | — | xAI | — | 0 | 200 |
| aion-labs/aion-3.0-mini | — | AionLabs | — | 0 | 200 |
| aion-labs/aion-3.0 | — | AionLabs | — | 0 | 200 |
| anthropic/claude-sonnet-5 | — | Amazon Bedrock, Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-sonnet-5:batch | — | — | — | — | 200 |
| sakana/fugu-ultra | — | Sakana AI | — | 0 | 200 |
| google/gemini-3-pro-image | — | Google, Google AI Studio | — | 0 | 200 |
| z-ai/glm-5.2 | — | Alibaba, Baidu, BaseTen, CoreWeave, DeepInfra, DigitalOcean, Featherless, Friendli, Parasail, SiliconFlow, StreamLake, Together, Wafer, Z.AI | — | 0 | 200 |
| moonshotai/kimi-k2.7-code | — | Alibaba, Azure, CoreWeave, Inceptron, Moonshot AI, SiliconFlow | — | 0 | 200 |
| anthropic/claude-fable-5 | — | Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-fable-5:batch | — | — | — | — | 200 |
| nvidia/nemotron-3-ultra-550b-a55b | — | BaseTen, DeepInfra, Fireworks, KT | — | 0 | 200 |
| nvidia/nemotron-3-ultra-550b-a55b:free | — | Nvidia | — | -5 | 200 |
| qwen/qwen3.7-plus | — | Alibaba | — | 0 | 200 |
| qwen/qwen3.7-plus:batch | — | Alibaba | — | 0 | 200 |
| minimax/minimax-m3 | — | CoreWeave, DeepInfra, Minimax, Parasail | — | 0 | 200 |
| minimax/minimax-m3:batch | — | DeepInfra | — | 0 | 200 |
| stepfun/step-3.7-flash | — | StepFun | — | 0 | 200 |
| anthropic/claude-opus-4.8 | — | Amazon Bedrock, Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-opus-4.8:batch | — | — | — | — | 200 |
| qwen/qwen3.7-max | — | Alibaba | — | 0 | 200 |
| google/gemini-3.5-flash | — | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-3.5-flash:batch | — | Google | — | 0 | 200 |
| google/gemini-3.1-flash-lite | — | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-3.1-flash-lite:batch | — | Google | — | 0 | 200 |
| openai/gpt-chat-latest | — | OpenAI | — | 0 | 200 |
| x-ai/grok-4.3 | — | xAI | — | 0 | 200 |
| x-ai/grok-4.3:batch | — | xAI | — | 0 | 200 |
| mistralai/mistral-medium-3-5 | — | Mistral | — | 0 | 200 |
| mistralai/mistral-medium-3-5:batch | — | Mistral | — | 0 | 200 |
| nvidia/nemotron-3-nano-omni-30b-a3b-reasoning:free | — | Nvidia | — | -2 | 200 |
| qwen/qwen3.5-plus-20260420 | — | Alibaba | — | 0 | 200 |
| qwen/qwen3.6-flash | — | Alibaba | — | 0 | 200 |
| qwen/qwen3.6-35b-a3b | — | AkashML, Ambient, CoreWeave, Darkbloom, DeepInfra, Parasail, PrimeIntellect, SiliconFlow | — | 0 | 200 |
| qwen/qwen3.6-27b | — | Alibaba, Chutes, DeepInfra, Reka, SiliconFlow | — | 0 | 200 |
| qwen/qwen3.6-27b:tee | — | Chutes | — | 0 | 200 |
| openai/gpt-5.5-pro | — | OpenAI | — | 0 | 200 |
| openai/gpt-5.5-pro:batch | — | — | — | — | 200 |
| openai/gpt-5.5 | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.5:batch | — | — | — | — | 200 |
| deepseek/deepseek-v4-pro | — | Alibaba, Azure, Baidu, DeepInfra, Relace, SiliconFlow | — | 0 | 200 |
| deepseek/deepseek-v4-flash | — | Azure, Baidu, Cohere, DeepInfra, Parasail, SiliconFlow, StreamLake | — | 0 | 200 |
| moonshotai/kimi-k2.6 | — | Azure, CoreWeave, Crusoe, DeepInfra, DigitalOcean, Inceptron, Moonshot AI, Parasail, SiliconFlow | — | 0 | 200 |
| anthropic/claude-opus-4.7 | — | Amazon Bedrock, Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-opus-4.7:batch | — | — | — | — | 200 |
| z-ai/glm-5.1 | — | Alibaba, Baidu, Chutes, SiliconFlow, StreamLake | — | 0 | 200 |
| z-ai/glm-5.1:tee | — | Chutes | — | 0 | 200 |
| google/gemma-4-26b-a4b-it | — | AkashML, Amazon Bedrock, Chutes, Cloudflare, CoreWeave, Darkbloom, DeepInfra, Google, Inferact vLLM, Inworld, Io Net, Makora, NextBit, Parasail, PrimeIntellect, SiliconFlow | — | 0 | 200 |
| google/gemma-4-26b-a4b-it:free | — | Google AI Studio | — | 0 | 200 |
| google/gemma-4-26b-a4b-it:tee | — | Chutes, Cohere | — | 0 | 200 |
| google/gemma-4-31b-it | — | AkashML, Amazon Bedrock, Chutes, CoreWeave, Crusoe, DeepInfra, Featherless, Friendli, Inferact vLLM, Inworld, KT, Modal, ModelRun, NextBit, OpenInference, Parasail, PrimeIntellect, SambaNova, SiliconFlow | — | 0 | 200 |
| google/gemma-4-31b-it:free | — | Google AI Studio | — | 0 | 200 |
| google/gemma-4-31b-it:tee | — | Chutes, Cohere, Tinfoil | — | 0 | 200 |
| qwen/qwen3.6-plus | — | Alibaba | — | 0 | 200 |
| z-ai/glm-5v-turbo | — | Z.AI | — | 0 | 200 |
| x-ai/grok-4.20 | — | xAI | — | 0 | 200 |
| rekaai/reka-edge | — | Reka | — | 0 | 200 |
| minimax/minimax-m2.7 | — | Groq | — | 0 | 200 |
| openai/gpt-5.4-nano | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.4-nano:batch | — | — | — | — | 200 |
| openai/gpt-5.4-mini | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.4-mini:batch | — | — | — | — | 200 |
| mistralai/mistral-small-2603 | — | Mistral | — | 0 | 200 |
| mistralai/mistral-small-2603:batch | — | Mistral | — | 0 | 200 |
| nvidia/nemotron-3-super-120b-a12b | — | DeepInfra | — | 0 | 200 |
| bytedance-seed/seed-2.0-lite | — | Seed | — | 0 | 200 |
| qwen/qwen3.5-9b | — | Darkbloom, DeepInfra, Parasail, PrimeIntellect, SiliconFlow, Together | — | 0 | 200 |
| openai/gpt-5.4-pro | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.4-pro:batch | — | — | — | — | 200 |
| openai/gpt-5.4 | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.4:batch | — | — | — | — | 200 |
| google/gemini-3.1-flash-lite-preview | 2026-12-28 | Google AI Studio | — | 0 | 200 |
| bytedance-seed/seed-2.0-mini | — | Seed | — | 0 | 200 |
| qwen/qwen3.5-35b-a3b | — | Alibaba, Darkbloom, DeepInfra, Parasail, SiliconFlow | — | 0 | 200 |
| qwen/qwen3.5-27b | — | Alibaba, Chutes, DeepInfra, SiliconFlow | — | 0 | 200 |
| qwen/qwen3.5-27b:tee | — | Chutes | — | 0 | 200 |
| qwen/qwen3.5-122b-a10b | — | Alibaba | — | 0 | 200 |
| qwen/qwen3.5-flash-02-23 | — | Alibaba | — | 0 | 200 |
| google/gemini-3.1-pro-preview-customtools | — | Google AI Studio | — | 0 | 200 |
| openai/gpt-5.3-codex | — | Azure, OpenAI | — | 0 | 200 |
| aion-labs/aion-2.0 | — | AionLabs | — | 0 | 200 |
| google/gemini-3.1-pro-preview | — | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-3.1-pro-preview:batch | — | Google | — | 0 | 200 |
| anthropic/claude-sonnet-4.6 | — | Amazon Bedrock, Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-sonnet-4.6:batch | — | — | — | — | 200 |
| qwen/qwen3.5-plus-02-15 | — | Alibaba | — | 0 | 200 |
| qwen/qwen3.5-397b-a17b | — | Alibaba, DeepInfra, Parasail, StreamLake | — | 0 | 200 |
| minimax/minimax-m2.5 | — | DigitalOcean | — | 0 | 200 |
| z-ai/glm-5 | — | Amazon Bedrock, Baidu, SiliconFlow, StreamLake | — | 0 | 200 |
| anthropic/claude-opus-4.6 | — | Amazon Bedrock, Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-opus-4.6:batch | — | — | — | — | 200 |
| qwen/qwen3-coder-next | — | Parasail | — | 0 | 200 |
| moonshotai/kimi-k2.5 | 2027-01-26 | Amazon Bedrock, Azure, SiliconFlow | — | 0 | 200 |
| openai/gpt-audio | 2027-01-20 | OpenAI | — | 0 | 200 |
| openai/gpt-audio-mini | 2027-01-20 | OpenAI | — | 0 | 200 |
| z-ai/glm-4.7-flash | — | Cloudflare | — | 0 | 200 |
| openai/gpt-5.2-codex | — | Azure | — | 0 | 200 |
| z-ai/glm-4.7 | — | DeepInfra | — | 0 | 200 |
| google/gemini-3-flash-preview | — | Google, Google AI Studio | — | 0 | 200 |
| google/gemini-3-flash-preview:batch | — | Google | — | 0 | 200 |
| openai/gpt-5.2-chat | — | — | — | — | 200 |
| openai/gpt-5.2-pro | — | OpenAI | — | 0 | 200 |
| openai/gpt-5.2-pro:batch | — | — | — | — | 200 |
| openai/gpt-5.2 | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.2:batch | — | — | — | — | 200 |
| relace/relace-search | — | Relace | — | 0 | 200 |
| z-ai/glm-4.6v | — | Z.AI | — | 0 | 200 |
| openai/gpt-5.1-codex-max | — | Azure | — | 0 | 200 |
| amazon/nova-2-lite-v1 | — | Amazon Bedrock | — | 0 | 200 |
| mistralai/ministral-14b-2512 | — | Mistral | — | 0 | 200 |
| mistralai/ministral-8b-2512 | — | Mistral | — | 0 | 200 |
| mistralai/ministral-8b-2512:batch | — | Mistral | — | 0 | 200 |
| mistralai/ministral-3b-2512 | — | Mistral | — | 0 | 200 |
| mistralai/mistral-large-2512 | — | Amazon Bedrock, Mistral | — | 0 | 200 |
| mistralai/mistral-large-2512:batch | — | Mistral | — | 0 | 200 |
| deepseek/deepseek-v3.2 | — | Baidu, DeepInfra, Featherless, SiliconFlow | — | 0 | 200 |
| anthropic/claude-opus-4.5 | — | Amazon Bedrock, Anthropic, Azure, Claude Platform on AWS, Google | — | 0 | 200 |
| anthropic/claude-opus-4.5:batch | — | — | — | — | 200 |
| openai/gpt-5.1 | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-5.1:batch | — | — | — | — | 200 |
| openai/gpt-5.1-codex | — | Azure | — | 0 | 200 |
| openai/gpt-5.1-codex-mini | — | Azure | — | 0 | 200 |
| mistralai/voxtral-small-24b-2507 | — | Mistral | — | 0 | 200 |
| openai/gpt-oss-safeguard-20b | — | Amazon Bedrock, Groq | — | 0 | 200 |
| anthropic/claude-haiku-4.5 | — | Amazon Bedrock, Anthropic, Azure, Google | — | 0 | 200 |
| anthropic/claude-haiku-4.5:batch | — | — | — | — | 200 |
| qwen/qwen3-vl-8b-instruct | — | Parasail | — | 0 | 200 |
| qwen/qwen3-vl-30b-a3b-instruct | — | DeepInfra, SiliconFlow | — | 0 | 200 |
| z-ai/glm-4.6 | — | DeepInfra | — | 0 | 200 |
| anthropic/claude-sonnet-4.5 | — | Amazon Bedrock | — | 0 | 200 |
| deepseek/deepseek-v3.2-exp | — | SiliconFlow | — | 0 | 200 |
| qwen/qwen3-vl-235b-a22b-instruct | — | DeepInfra, Parasail | — | 0 | 200 |
| deepseek/deepseek-v3.1-terminus | — | SiliconFlow | — | 0 | 200 |
| qwen/qwen3-coder-flash | — | Alibaba | — | 0 | 200 |
| qwen/qwen3-next-80b-a3b-instruct | — | DeepInfra, Parasail | — | 0 | 200 |
| deepseek/deepseek-chat-v3.1 | — | DeepInfra, SiliconFlow | — | 0 | 200 |
| openai/gpt-5 | 2027-02-09 | Azure | — | 0 | 200 |
| openai/gpt-5-mini | — | Azure | — | 0 | 200 |
| openai/gpt-5-nano | 2027-02-09 | Azure | — | 0 | 200 |
| openai/gpt-oss-120b | — | AkashML, Amazon Bedrock, BaseTen, Cerebras, CoreWeave, Crusoe, DeepInfra, DigitalOcean, Google, Groq, Near AI, Nebius, Parasail, PrimeIntellect, SambaNova, SiliconFlow | — | 0 | 200 |
| openai/gpt-oss-120b:batch | — | DeepInfra | — | 0 | 200 |
| openai/gpt-oss-20b | — | AkashML, Amazon Bedrock, CoreWeave, Darkbloom, DeepInfra, Groq, Parasail, PrimeIntellect, SiliconFlow | — | 0 | 200 |
| openai/gpt-oss-20b:batch | — | DeepInfra | — | 0 | 200 |
| anthropic/claude-opus-4.1 | 2027-01-08 | Amazon Bedrock | — | 0 | 200 |
| anthropic/claude-opus-4.1:batch | 2026-12-28 | — | — | — | 200 |
| mistralai/codestral-2508 | 2026-12-31 | Mistral | — | 0 | 200 |
| mistralai/codestral-2508:batch | 2026-12-31 | Mistral | — | 0 | 200 |
| qwen/qwen3-coder-30b-a3b-instruct | — | Amazon Bedrock, SiliconFlow | — | 0 | 200 |
| qwen/qwen3-30b-a3b-instruct-2507 | — | Nebius, SiliconFlow | — | 0 | 200 |
| z-ai/glm-4.5-air | — | SiliconFlow, Z.AI | — | 0 | 200 |
| qwen/qwen3-coder | — | DeepInfra | — | 0 | 200 |
| google/gemini-2.5-flash-lite | — | Google AI Studio | — | 0 | 200 |
| qwen/qwen3-235b-a22b-2507 | — | DeepInfra, Parasail | — | 0 | 200 |
| mistralai/mistral-small-3.2-24b-instruct | — | DeepInfra, Parasail | — | 0 | 200 |
| google/gemini-2.5-pro-preview | 2026-12-28 | — | — | — | HTTPError: 404 Client Error: Not Found for url: https://openrouter.ai/api/v1/models/google/gemini-2.5-pro-preview/endpoints |
| deepseek/deepseek-r1-0528 | — | DeepInfra, Featherless, SiliconFlow, StreamLake | — | 0 | 200 |
| qwen/qwen3-30b-a3b | — | DeepInfra | — | 0 | 200 |
| qwen/qwen3-14b | — | DeepInfra, NextBit | — | 0 | 200 |
| qwen/qwen3-32b | — | DeepInfra, SiliconFlow, Tenstorrent | — | 0 | 200 |
| openai/gpt-4.1 | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-4.1:batch | — | — | — | — | 200 |
| openai/gpt-4.1-mini | 2027-01-14 | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-4.1-mini:batch | 2027-01-14 | — | — | — | 200 |
| openai/gpt-4.1-nano | — | Azure | — | 0 | 200 |
| meta-llama/llama-4-maverick | — | Parasail | — | 0 | 200 |
| meta-llama/llama-4-scout | — | DeepInfra | — | 0 | 200 |
| deepseek/deepseek-chat-v3-0324 | — | Featherless, SiliconFlow | — | 0 | 200 |
| mistralai/mistral-small-3.1-24b-instruct | — | Cloudflare | — | 0 | 200 |
| google/gemma-3-12b-it | — | DeepInfra, NextBit | — | 0 | 200 |
| cohere/command-a | — | Cohere | — | 0 | 200 |
| google/gemma-3-27b-it | — | DeepInfra, Parasail | — | 0 | 200 |
| qwen/qwen-plus | — | Alibaba | — | 0 | 200 |
| deepseek/deepseek-chat | — | DeepInfra, StreamLake | — | 0 | 200 |
| cohere/command-r7b-12-2024 | — | Cohere | — | 0 | 200 |
| meta-llama/llama-3.3-70b-instruct | — | AkashML, Amazon Bedrock, Cloudflare, CoreWeave, DeepInfra, Groq, Parasail | — | 0 | 200 |
| amazon/nova-lite-v1 | — | Amazon Bedrock | — | 0 | 200 |
| amazon/nova-micro-v1 | — | Amazon Bedrock | — | 0 | 200 |
| amazon/nova-pro-v1 | — | Amazon Bedrock | — | 0 | 200 |
| openai/gpt-4o-2024-11-20 | — | OpenAI | — | 0 | 200 |
| qwen/qwen-2.5-72b-instruct | — | DeepInfra | — | 0 | 200 |
| cohere/command-r-08-2024 | — | Cohere | — | -2 | 200 |
| cohere/command-r-plus-08-2024 | — | Cohere | — | 0 | 200 |
| openai/gpt-4o-2024-08-06 | — | Azure, OpenAI | — | 0 | 200 |
| meta-llama/llama-3.1-70b-instruct | — | Amazon Bedrock | — | 0 | 200 |
| meta-llama/llama-3.1-8b-instruct | — | Amazon Bedrock, CoreWeave, DeepInfra, Groq | — | 0 | 200 |
| mistralai/mistral-nemo | — | DeepInfra, Io Net, NextBit, Parasail | — | 0 | 200 |
| openai/gpt-4o-mini | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-4o-mini-2024-07-18 | — | OpenAI | — | 0 | 200 |
| openai/gpt-4o-mini:batch | — | — | — | — | 200 |
| openai/gpt-4o | — | Azure, OpenAI | — | 0 | 200 |
| openai/gpt-4o-2024-05-13 | 2027-01-13 | Azure | — | 0 | 200 |
| openai/gpt-4o:batch | — | — | — | — | 200 |

## Interpretation rules

- A non-null OpenRouter `expiration_date` excludes that exact route from new AgentBus assignments. The full exact list/date/rationale is in [`model-lifecycle-removals-2026-12-24.md`](model-lifecycle-removals-2026-12-24.md).
- A publisher’s native API/CLI lifecycle applies to an OpenRouter route only when its actual current serving endpoint and the exact upstream model identity match the authoritative lifecycle notice. Multi-host routes and ambiguous dated aliases are not removed by inference.
- Endpoint `status` is preserved verbatim. Do not interpret integer statuses as deprecation unless OpenRouter documents that mapping.
- This matrix is historical evidence, never a fallback catalog.
