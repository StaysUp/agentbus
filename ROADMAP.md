# Roadmap

The basic direction. Not a dated plan. Each issue sits in a milestone, so you can see what comes first.

## Done: one developer, many agents (0.6.x, up to 0.6.15)

- **Any agent, any model.** Claude Code, Codex, Antigravity and OpenCode, and any model through OpenRouter.
- **Agents work together.** One agent asks another, from any vendor, to answer, build or check its work.
- **Each agent has a mode.** Direct works in your folder; Copy works in its own copy, and your code changes only when
  you Apply; Sandbox is Copy with your permission rules on.
- **Talk to a busy agent.** A message reaches it while it works.
- **See everything.** Every model call and what it cost, and a live map of who asked whom.
- **API keys.** Scripts and tools reach AgentBus with keys of their own.

## Now: a clearer record, a cleaner machine (0.6.16 and after)

- **What each agent spent,** per agent and per request.
- **A finished turn leaves nothing running** on your machine.
- **Fewer surprises inside the wall** for the tools an agent runs.
- **Agents that run AgentBus:** a Direct agent can manage it as you can. Approvals stay yours.
- **Agents that build a team:** an agent starts another agent in its own workspace, and hears back when the work
  is done.
- **Pick or make a folder** for a session, from the cockpit or the API.
- **AgentBus under other tools:** another tool can drive your agents with its own key, and its own approval before
  anything is applied.

## Next: programs (0.7)

Standing instructions that react to events: something happens (a new pull request, a message), agents do the work,
an action goes out (a review, a reply). Checks, landings and choosing a model within a budget become programs, outside
the core.

## Then

- **0.8, connections:** other services your agents work with, their credentials kept by AgentBus, never by an agent.
- **0.9, hosted control:** one shared place to run and watch agents, while the work runs on your own machines.
- **1.0, teams:** more than one person, each with their own agents, sharing the ones they choose.

## Where help is welcome

Issues labelled **wanted now** matter most this month; **good first issue** are small with a starting point in the
code; **design first** means: post a short plan in the issue before writing code.

- **Usage reports:** use AgentBus on your own work and tell us what got in the way (see CONTRIBUTING.md).
- **More model routes:** local OpenAI-compatible endpoints (Ollama, LM Studio), the OpenAI Chat Completions format.
- **More harnesses:** the Gemini CLI on its Google sign-in, and with AgentBus tools; Muse Code.
- **Roles:** start an agent from a role file, such as the ones in agency-agents.
- **The first-run path:** clearer messages, the install script, the README.
- **Prices that stay current:** where the built-in price table drifts from a public source.
- **Testing:** the first ten minutes (UI and UX rough edges), and security holes.

Ideas and requests: open an issue.
