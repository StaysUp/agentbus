# Design principles

How AgentBus is built. Every design and every review checks against this list.
One line each, with a short reason where it helps.

## What AgentBus is for

1. **Agents decide. AgentBus remembers, wakes and limits.** Facts and triggers
   are deterministic; decisions are left to agents, with rails and a record.
2. **Goals, not procedures.** A request says what is wanted. The agent decides
   how.
3. **How an agent works is its own business.** A model, a CLI, a plain program
   or a script. If you can ask it, it answers and it does work, it is an agent.
4. **Limit what an agent may do, never how it thinks.** AgentBus enforces the
   walls: folders, commands, budgets, permissions. It never trusts an agent to
   keep its own budget.
5. **An agent acts with its owner's authority,** narrowed only by limits the
   owner set.
6. **The person manages work, never machinery.** Copies, context and runners are
   AgentBus's job.
7. **Nothing reaches your folder until you apply it** (Copy and Sandbox). Review
   comes before Apply, not after.
8. **Secrets never reach the record.** No credential, header value or token is
   written to an event, a log or a file.
27. **We build the promises; everything else we adopt.** The promises are ours
    to build and review hardest: the wall, Apply, keys, the record, policies,
    budgets, cross-vendor review. Everything else (integrations, agents,
    programs, channels) comes from standards, packages in the registry,
    adapters, or code already proven elsewhere, and goes through one path that
    keeps the promises. Promises without convenience don't get adopted;
    convenience we rebuild from scratch is time the promises needed.

## How the core is built

9. **No custom rulings in core.** One rule for every vendor, route and flow. A
   special case goes outside the core, as a program that is visible and
   replaceable. Per-vendor facts live in the harness registry as data, never as
   `if vendor == ...` in core code.
10. **Extend the primitive one step; never build a parallel system.**
11. **One owner for each fact,** enforced by the compiler or the schema
    (distinct types, one record), not by people remembering.
12. **Async by default.** A call returns as soon as its work is recorded.
    Results arrive later, as an event or by reading the record.
13. **Parts talk only through the event log or the public API.** None reaches
    into another's internals.
14. **The API describes itself.** The OpenAPI document at `/api/v0/openapi.json`
    is the contract. `docs/` holds only the guide the service serves.
15. **Our dependencies are invisible.** What AgentBus needs ships with it,
    pinned. The person's own tools (their CLIs, their git) stay theirs: AgentBus
    detects and reports them, and never installs or manages them.
16. **Start simple, from what already works.** Build on what exists and on what
    the record already shows, before new probes or new parts. Ship the smallest
    version that works, say what it leaves out, and widen it from real use.
23. **A write names the version it read.** Every change to a stored thing (a
    setting, an agent, a thread's status) carries the version it was based on
    (HTTP's `ETag` / `If-Match`). A change based on an old version is refused,
    never silently applied.

26. **Record first, act later.** The first step for anything new that AgentBus
    sees (a vendor's side call, a changed tool, a machine fact) is to record it
    and show it. Acting on it, by refusing, asking or deciding, comes in a later
    step, built on what the record shows.

## How we decide and change things

17. **References first.** Before designing a core piece, read how existing
    systems solved the same problem, and say in one line what we take and why
    ours differs.
18. **Fix the root cause.** No defensive backstop on top of a root fix.
19. **When one area keeps failing review, replace the mechanism.** If two review
    rounds in a row find new problems of the same shape, stop patching: find the
    one rule that makes every case impossible, enforce it in types or schema,
    and add a test for each earlier finding.
20. **Verify before claiming.** No "probably". Check the code, the record or the
    logs, and cite what you checked.
21. **A reviewer is never the author,** and preferably another vendor's model. A
    review request says what the change is for and asks for findings; it never
    carries the author's conclusion.
22. **Experiments change one thing.** A baseline and a variant, in the same
    window, read before the next step.
24. **If a design can't be said in a few lines, it isn't understood yet.**
    Simplify it before building. A design that needs long explanations is
    usually mixing two things that want an edge between them.
25. **Each document has one reader.** The README is for the person: what
    AgentBus does for them and how to start, in the fewest true words.
    `llms.txt` is for an agent inside a turn. The API description
    (`/api/v0/openapi.json`) is for scripts and clients. `AGENTS.md` and
    `CONTRIBUTING.md` are for those who change the code. Each says who it is
    for in its first line and points the others to theirs; none repeats
    another's content.
