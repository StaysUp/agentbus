# Roadmap

The basic direction. Not a dated plan. Each issue sits in a milestone, so you can see what comes first.

## Done: one developer, many agents (up to 0.7.8)

- **Any agent, any model.** Claude Code, Codex, Antigravity and OpenCode, and any model through OpenRouter.
- **Agents work together.** One agent asks another, from any vendor, to answer, build or check its work.
- **Work in your folder, or away from it.** On a folder of yours, an agent's edits land there at once. With no folder it
  works in a scratch of the session's own.
- **Start with an agent and a prompt.** Archiving a session takes all it started with it.
- **Talk to a busy agent.** A message reaches it while it works.
- **See everything.** Every model call, a live map of who asked whom, and what each agent, key, session and turn cost.
- **One permission system.** Each agent has its own key, and the key's lines say what it may do, with integrations too.
- **GitHub without handing out your token.** AgentBus adds it to each call; no agent holds it.
- **Ready-made agents and integrations,** each saying what it needs.
- **0.7.6, tools and automations:** a tool is one action an agent can take, such as asking another agent, and you can add
  your own. An automation runs several in order: on a timer, after an event or when asked.
- **0.7.7, agents work without copies:** an agent that needs a place of its own works in an empty scratch and opens a
  pull request. This took the place of Copy and Apply, which are gone.
- **0.7.8, agents from packages:** every new agent starts from a package, has a home of its own, and runs only on a
  machine that has what it needs.

## Now: 0.8, the structure right

One release, when it is solid. There is no 0.7.9: what was planned for it ships in 0.8.

- **The box goes:** no agent runs in it any more. What limits an agent is the machine it runs on, and
  what its key may do.
- **Attach a machine:** one command and a code made ahead, so nobody has to approve it while it waits.
  It is attached while its runner runs: stop the runner and nothing is left running there.
- **The guide covers machines:** how to join one, approve it and label it, so your assistant can do it.

Smaller releases follow, 0.8.1 and on, when they are needed. The first thing they bring: each key sees
only its own work and that of the keys below it, unless a policy line shares more.

## Then

- **0.9, almost ready for production:** a team on one control. A person or a team is a key. Work runs
  on the machines of whoever started it first, with cost and a spend limit per key. Then polish.
- **1.0, production:** one build, three ways to run it: on one PC, hosted by us for a team, or in your
  own cloud. With a promise on upgrades.

Your own assistant can do each of these with a key, the guide and the API.

## Later

Searching a folder of markdown notes, events from other services, and a ready-made runner image.

## Where help is welcome

Issues labelled **wanted now** matter most this month; **good first issue** are small with a starting point in the
code; **design first** means: post a short plan in the issue before writing code.

- **Usage reports:** use AgentBus on your own work and tell us what got in the way (see CONTRIBUTING.md).
- **More model routes:** local OpenAI-compatible endpoints (Ollama, LM Studio), the OpenAI Chat Completions format.
- **More harnesses:** the Gemini CLI, Muse Code.
- **The first-run path:** clearer messages, the install script, the README.
- **Prices that stay current:** where the built-in price table drifts from a public source.
- **Testing:** the first ten minutes (UI and UX rough edges), and security holes.

Ideas and requests: open an issue.
