# Model catalogs, exact IDs and provider lifecycle

This document describes how AgentBus discovers the models an agent can use,
why each access path has its own source of truth, and when a model ID is
withheld from new-agent selection. The selectable string is always the exact
ID returned by the authoritative catalog. AgentBus does not replace it with a
shortened marketing name or silently rewrite an old ID to a suggested model.

The policy is deliberately **provider- and access-specific**. A lifecycle
notice for a publisher's native API does not automatically apply to an
OpenRouter route, an Antigravity subscription, a Codex subscription, or a
model served by another endpoint host. A model number, age, preview suffix,
or publisher-looking namespace is not evidence of retirement.

## Why the catalog changed

The earlier picker inputs mixed several kinds of information:

* a short, checked-in OpenRouter starter list that could age independently of
  OpenRouter's current route inventory;
* static Antigravity model suggestions that could be shown to an account even
  when that account's own CLI did not accept them;
* fixed Claude Code version suggestions even though Claude Code documents
  moving family aliases for its subscription interface;
* model cache contents from an earlier runner read, which could be older than
  the runner's latest machine probe; and
* vendor APIs that expose different lifecycle fields and meanings.

The new behavior separates *discovery* from *lifecycle*. Each adapter reads
its source's current catalog or documented lifecycle contract. The runner
reports only exact IDs from subscription-owned CLIs. The API carries
exclusion reasons to clients and enforces OpenRouter exclusions when an
agent is saved, not only when the Cockpit displays a list.

## Catalog authority by access path

| Access path | Authority used by AgentBus | How the result is used |
| --- | --- | --- |
| Anthropic API key | Anthropic `GET /v1/models`, requesting `lifecycle[]=active` | Only records explicitly marked `active` enter the new-agent catalog. `deprecated` and `retired` records are not offered. |
| OpenAI API key | Authenticated OpenAI `GET /v1/models`, with `after`, `limit` and `order` pagination | Exact organization-visible IDs with `shutdown_date == null` remain selectable. Any non-null date means OpenAI has announced retirement, even when the future date means existing requests can still work. |
| Gemini Developer API key (where a harness uses the native API) | Google's `models.list`, filtered to `generateContent`, plus the exact-ID Gemini Developer API deprecation schedule | The exact retired, deprecated-alias and announced-shutdown IDs in the source ledger are withheld. This table applies only to the Gemini Developer API. The registered Antigravity harness does not use this broad list. |
| Antigravity subscription | `agy models` on each connected runner | The runner reports the IDs that its own installed CLI/account currently lists. There is no static Hydrogen/Neon/Carbon/Helium fallback. |
| Antigravity API-key access | Antigravity's own model-listing command in a clean, isolated CLI home with a placeholder key and no inference request | Only IDs that the installed Antigravity CLI itself accepts are offered. It is intentionally not replaced with the broader Gemini Developer API list. |
| Claude Code subscription | Claude Code's documented `--model` aliases | `opus`, `fable`, `sonnet` and `haiku` are the moving family aliases. The installed CLI/account resolves them; they are not represented as pinned API snapshots. |
| Codex subscription | `codex debug models` on each connected runner | The runner decodes the live catalog and reports visible exact slugs only. Hidden records and unrelated catalog fields do not cross to control. |
| OpenRouter | Public `/api/v1/models` plus account-scoped `/api/v1/models/user` when the OpenRouter secret is set | Both use `supported_parameters=tools`. The public inventory is always read for route-wide `expiration_date` exclusions; the account inventory determines which IDs are selectable for that key. |
| xAI provider | Authenticated `GET /v1/language-models` plus `GET /v1/models` | The language-model list defines the selectable chat/image-understanding subset and supplies aliases, modalities and reasoning metadata. Context length is joined from the companion model list by exact canonical ID. |

The catalog does not claim to discover every model sold by every publisher.
It reports only what the supported AgentBus access path can use. For example,
the Gemini Developer API catalog and Antigravity's `agy models` catalog are
separate because the Antigravity CLI accepts its own account-specific IDs.
Likewise, Codex and Claude Code subscriptions are not replaced with the
publisher's generic API inventory.

## Lifecycle rules: similar words, different contracts

### Anthropic

Anthropic's Models API exposes `lifecycle` values `active`, `deprecated` and
`retired`. The API's default list can include deprecated records. A deprecated
model remains callable for existing access but is closed to new adopters;
retired means inference requests fail. AgentBus explicitly requests
`lifecycle[]=active` and checks the returned field before accepting a row.
This is an Anthropic rule, not a generic filter for model APIs.

### OpenAI

The authenticated Models API lists models available to the organization and
exposes an optional `shutdown_date`. OpenAI's deprecation documentation says
that a model is Deprecated after retirement is announced and may continue to
work until that shutdown date; Shutdown means it no longer accepts requests.
For a *new-agent selection* list, AgentBus excludes a model as soon as
`shutdown_date` is non-null. This avoids offering a model already announced
for retirement just because its final shutdown is in the future. Pagination
uses the API's `last_id`/`after` contract and retains only exact IDs with a
null date. This rule is not copied to other providers.

### Google Gemini Developer API

Google distinguishes deprecation (support is announced to end) from shutdown
(the endpoint is no longer available). Some deprecated API aliases remain
callable but transparently route to another model; the old ID can therefore
misrepresent which model actually answers. AgentBus filters exact IDs using
the Gemini Developer API deprecation schedule, rather than inferring status
from a version number or the word `preview`.

The exact direct-API IDs in the 2026-12-24 source ledger are recorded in
[`evidence/model-lifecycle-removals-2026-12-24.md`](evidence/model-lifecycle-removals-2026-12-24.md).
The implementation separates shutdown dates from the two explicitly
non-selectable aliases (`gemini-3.5-flash` and `gemini-3.7-flash`). It also
keeps the 2027-01-30 TTS shutdown entries separate from models already shut
down. A date in the future is an announced retirement, not a claim that
requests have already stopped working.

This direct Gemini table is not used for Antigravity, Vertex AI, or OpenRouter.
The Antigravity subscription list comes from `agy models`. OpenRouter routes
are governed by OpenRouter's own route metadata unless an exact upstream ID
and every current serving host independently prove another publisher rule.

### OpenRouter

OpenRouter's Models API is the authority for routes through OpenRouter. The
request asks for `supported_parameters=tools` because AgentBus coding-agent
calls require tool support. Without a saved OpenRouter key, the public list is
the selectable list. With a key, `/models/user` supplies the account-scoped
selection list and therefore respects that key's guardrails, provider choices
and privacy settings.

The public `/models` list is fetched in both cases. That is intentional: an
account-scoped list can omit an expired route because of account preferences,
but it must not erase OpenRouter's global lifecycle notice. Every exact
public route whose `expiration_date` is non-null is withheld from new
selection, including a future date. An empty string is still non-null in the
wire response and is treated as a source-provided expiration value, not
silently reinterpreted as null.

#### Native publisher lifecycle on an OpenRouter route

A publisher namespace does not prove who serves a route. OpenRouter can offer
the same `publisher/model` ID through several hosts, with independent
availability and lifecycle. AgentBus applies Mistral's native deprecation
only to four exact candidate IDs and only when the *current* endpoint lookup
returns one or more endpoints and every `provider_name` is `Mistral`.

The source audit checked these exact routes:

| Exact route | Observed endpoint hosts in the 2026-12-24 capture | Decision |
| --- | --- | --- |
| `mistralai/mistral-medium-3-5` | Mistral | Exclude: exact native model is deprecated. |
| `mistralai/mistral-medium-3-5:batch` | Mistral | Exclude: exact native model is deprecated. |
| `mistralai/mistral-large-2512:batch` | Mistral | Exclude: exact native model is deprecated. |
| `mistralai/mistral-large-2512` | Mistral, Amazon Bedrock | Keep: the same route has a separately served Bedrock endpoint, so Mistral's native status does not establish that every route host is retired. |

Mistral's official model table lists Mistral Large 3 (`mistral-large-2512`)
and Mistral Medium 3.5 (`mistral-medium-3-5`) as deprecated on October 31,
2026, with retirement scheduled for April 30, 2027. The `date` carried for
these exclusions is the scheduled retirement date; the reason records that
the deprecation has already been announced. The endpoint-host test is made at
catalog refresh time because hosting can change. A failed or empty host lookup
is not proof of retirement, so the candidate remains selectable under
OpenRouter's own `expiration_date` rule.

The same discipline is used for other publishers in the route audit: exact
ID equivalence and serving-host identity must both be established before a
publisher-native notice can be applied. Dated Google endpoint IDs, aliases,
multi-host routes and failed endpoint lookups are recorded as unresolved,
not removed by guessed suffix stripping or namespace matching.

### Antigravity and Claude Code subscriptions

Antigravity is queried by its own CLI on the runner. Its account catalog can
change with the installed CLI, account and availability. The old static
`gemini-4-hydrogen-{low,medium,high,xhigh}` fallback is removed; an ID is not
shown just because it appeared on a different machine or in an earlier
sample. The parser accepts the CLI's tab-separated ID/label output and its
whitespace-column table, keeps only valid model-shaped IDs, de-duplicates,
and drops account text, table headings and labels.

Claude Code's subscription interface documents moving family aliases. The
picker now receives `opus`, `fable`, `sonnet` and `haiku`, not a checked-in set
of versioned API IDs pretending to be a live subscription inventory. A full
exact model ID can still be supplied as a custom value where the access path
allows it; Claude Code remains the final authority on whether that account
accepts it. This subscription change does not alter Anthropic API-key
lifecycle filtering.

### Codex subscription

Codex discovery runs the documented `codex debug models` command on the runner
that owns the local Codex installation and login. OpenAI currently labels this
diagnostic command Experimental; AgentBus uses it because the command prints
the raw catalog Codex actually sees for that signed-in account, rather than a
generic OpenAI API list. It does not pass `--bundled`, which would suppress the
remote refresh when the catalog is uncached. Its JSON stream is decoded into
visible exact slugs only. Fields such as model instructions and prompt
templates are ignored rather than copied into a runner report.
`visibility=hide` entries are not offered. The CLI output is bounded, and no
control process needs to read the user's Codex home or credentials.

### xAI

The xAI provider uses the authenticated `/v1/language-models` endpoint to
define the chat/image-understanding subset, not a stale hand-written list or
the broader generic model endpoint. That response provides the account's
language-model IDs, aliases, modalities and reasoning metadata. AgentBus also
reads `/v1/models` and joins `context_length` by the exact canonical ID; the
generic model list is not itself the selectable list, so image-generation-only
IDs are not introduced. Each canonical ID is preserved; each distinct alias
is a separate exact selectable string and is labeled as an alias for the
canonical model.

## Runner and credential boundaries

Subscription discovery belongs on the runner where the CLI and subscription
login exist. Control does not execute a user's CLI or read its sign-in. A
runner model refresh has a one-second command timeout, a 16 MiB output ceiling and
a 500-ID report ceiling. The parser validates and de-duplicates IDs before
they enter the machine capability report; arbitrary command output, email
addresses, instructions and unrelated JSON fields are not forwarded.

A definite signed-out/ineligible status is reported as a fresh empty list,
which clears that runner's former account models. An unknown sign-in status
does not by itself prevent a catalog read (Antigravity has no offline status
command). A post-turn cache can update a reported catalog only when its
timestamp is newer than the latest probe, so an older cache cannot overwrite
a newer probe result. The API also enforces the one-hour model-catalog age
independently of the runner heartbeat age: an online machine whose model
command keeps failing cannot keep advertising an old catalog indefinitely.
The API combines only recent runner reports by exact ID and returns
`available_on` runner names; saved agents themselves are not machine-bound.

API-key model lists use the secret store's restricted sender. Control does
not read a key value: the store attaches the secret to the request for its
configured host and does not follow redirects with the secret. For OpenRouter,
an absent key means public catalog; a set but unusable/unreadable key does not
silently downgrade to public data.

Provider and API-key catalogs are cached for at most one hour and can be
refreshed with `refresh=true`. Lifecycle-sensitive refreshes are fail-closed:
if the fresh request fails after the cache expires, AgentBus clears the old
selectable list and its exclusion snapshot and reports the error, rather than
serving IDs whose current lifecycle could not be verified. A caller whose
policy forbids refresh receives only the kept list and causes no vendor call.
Replacing or removing a provider/API key invalidates the matching cache key;
provider catalogs use their own `provider/{name}` namespace as well as the
credential namespace, so an xAI key rotation cannot leave the previous
account's model snapshot attached to the new key.

## Save-time enforcement and exact-ID behavior

The Cockpit list is not the security boundary. Creating an OpenRouter-backed
agent, or editing its harness/access/model assignment, performs a fresh
lifecycle lookup after the caller is authorized. The check requires the
`refreshModels` permission; an exact ID reported in the current exclusion set
is refused with its source-specific reason and date. If current lifecycle
state or the configured key cannot be verified, the API returns 503 and does
not save the assignment. A metadata-only edit (for example, a rename or
description change) does not reassign the model and remains possible for an
existing agent, even when that agent still has an older model ID.

The check does not treat absence from an account's visible `/models/user`
list as proof of deprecation. Users may intentionally supply custom IDs
outside that catalog; those are still permitted unless an authoritative
exact-ID exclusion exists. A provider may reject an unavailable custom ID at
execution time. An existing saved agent is not silently rewritten when a
model is excluded from new assignments; the exclusion applies to new
selection and explicit saves.

## Historical evidence and audit limits

The dated OpenRouter capture in this repository contains **398 exact
tool-capable route IDs across 43 publisher namespaces**. In that public
snapshot, 22 routes had a non-null OpenRouter `expiration_date`; host-verified
Mistral lifecycle evidence added three more exclusions. That gives 25
excluded and 373 remaining routes in that particular public sample. These
are point-in-time evidence counts, not hard-coded runtime totals. The live
authenticated `/models/user` list can differ by account and policy.

The provider-by-provider ledger explicitly says this is **not a completed
individual lifecycle sign-off for all 398 exact route IDs**. It records the
source investigated for all 43 namespaces, the verified exact matches, and
remaining unresolved matches. An unresolved case is retained unless
OpenRouter's own `expiration_date` excludes it. Do not report the 398-route
capture as proof that every publisher's entire model catalog was exhaustively
audited.

The captures and supporting records are kept under
[`docs/evidence/`](evidence/):

* `openrouter-tool-models-2026-12-24.json` and its Markdown rendering preserve
  the initial tool-capable route inventory.
* `openrouter-tool-models-live-2026-12-24.json` and its Markdown rendering
  preserve the refreshed exact IDs and route metadata used for the audit.
* `openrouter-endpoint-hosts-live-2026-12-24.json`,
  `openrouter-endpoint-host-audit-2026-12-24.md` and
  `openrouter-route-host-matrix-2026-12-24.md` preserve exact route-host
  observations and unresolved endpoint lookups.
* `model-lifecycle-removals-2026-12-24.md` lists the direct API IDs and
  provider-specific reasons used by the lifecycle code.
* `provider-lifecycle-audit-2026-12-24.md` records the 43 namespace audit
  status, exact-ID matches and follow-up gaps.

## Tests and review

The tests cover provider response shapes and pagination, Anthropic's active
filter, OpenAI's future and past shutdown dates, Gemini's exact deprecation
IDs and access-path separation, OpenRouter's public/account distinction,
OpenRouter expiration and host-verified Mistral exclusions, xAI aliases and
metadata, and cache behavior after a failed lifecycle refresh. Runner tests
cover exact-ID parsing, size/time bounds, signed-out clearing and the
probe-versus-post-turn cache timestamp rule. API tests also prove that a
recent machine heartbeat does not extend an expired subscription-model list.

The API exposes source metadata such as `capabilities`, `thinking`,
`context_length` and `available_on` only when the source reports it or it can
be joined by exact canonical ID. This backend change does not invent a single
cross-publisher reasoning-level vocabulary or add a generic reasoning-mode
control to the Cockpit; those controls must be wired to each harness/provider's
own supported request parameters rather than assuming every family behaves
like Anthropic or xAI.

For a provider lifecycle change, update three things together: the adapter,
a regression test using the provider's actual field/response shape, and the
dated source evidence. Do not add a model just because its name looks newer,
or remove one based on age, preview status, a namespace or another provider's
retirement schedule.

## Primary official references

* [Anthropic Models API](https://platform.claude.com/docs/en/api/models/list)
* [Anthropic model deprecations](https://platform.claude.com/docs/en/about-claude/model-deprecations)
* [Claude Code model configuration](https://code.claude.com/docs/en/model-config)
* [OpenAI Models API](https://developers.openai.com/api/reference/resources/models/methods/list)
* [OpenAI API deprecations](https://developers.openai.com/api/docs/deprecations)
* [Gemini Developer API deprecations](https://ai.google.dev/gemini-api/docs/deprecations)
* [Antigravity CLI model selection](https://antigravity.google/docs/cli/model-selection)
* [Codex developer CLI commands (`codex debug models`)](https://learn.chatgpt.com/docs/developer-commands)
* [OpenRouter Models API](https://openrouter.ai/docs/api_reference/models)
* [OpenRouter model endpoint API](https://openrouter.ai/docs/api/api-reference/endpoints/get-model-endpoints)
* [Mistral model lifecycle](https://docs.mistral.ai/models/)
* [xAI language-model and models APIs](https://docs.grok.com/developers/rest-api-reference/inference/models)
* [xAI function calling](https://docs.grok.com/developers/tools/function-calling)
