- **OpenCode agents can run on a local model.** Set `AGENTBUS_LOCAL_MODEL_URL`
  where control runs to a local OpenAI-compatible endpoint (Ollama, LM
  Studio, llama.cpp's server, vLLM), e.g. `http://127.0.0.1:11434/v1`. The
  provider "local" offers its endpoint's own models, and its calls take no
  key: every call is still recorded, and a turn on it refuses before it
  starts while the endpoint is not set. A local model's name is sent in the
  request body, never an argument, so it may be an absolute path, as
  llama.cpp's server names the .gguf file it serves; every other access
  still refuses a name starting with a slash. A harness's access reports
  its models as an array even when none are known, so adding a local
  agent before the endpoint is set shows the empty list instead of
  breaking the cockpit's agent form.
