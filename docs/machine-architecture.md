# Machine and runner architecture

AgentBus has one control plane and one runner on each machine that executes
work. A machine is not a second control plane: it is the host whose runner
owns particular folders and takes the jobs that belong to those folders.
This guide describes the boundaries in the current implementation. It is not
a promise of remote provisioning, VM management or resource-aware scheduling.

## The three parts

| Part | Owns | Does not own |
| --- | --- | --- |
| Control plane (`agentbus up`) | Durable event/store records, queue, scheduling, approvals, public API, settings and vendor credentials. | The contents of a remote machine's folders or the processes running on that machine. |
| Runner (`agentbus runner`) | The machine identity, its folder registry, local workspaces/copies, installed harness probes and the processes it starts. | The person's vendor credentials or the control plane's durable queue. |
| Folder side (`folders/`, `connector/`) | Reading the person's original folders, lending their base content to a copy, and applying an approved changeset. | Running the agent's turn. |

These are package and process boundaries, not just deployment conventions.
Control keeps folder references and recorded changes; the runner works in
copies; the folder side is the only part that reads or writes the person's
original folder. See the corresponding rules in [AGENTS.md](../AGENTS.md).

## How a machine becomes a runner

An additional machine uses the device-login flow in `jobs/login.go`:

1. The machine calls `POST /api/v0/runner/login` without a token. Control
   creates a pending sign-in and returns a short code for the machine to show,
   plus a token that can only poll that sign-in. It is not yet a runner.
2. The person reads the code on the machine and approves that exact code in
   the Cockpit (or refuses the pending sign-in). The pending record does not
   contain the displayed code, so approval requires the code from the machine.
3. The machine polls `GET /api/v0/runner/login` with its sign-in token. Once
   approved, that token becomes the runner's working token and the response
   includes the enrolled runner and its heartbeat/lease timings.
4. The runner saves its identity so a restart can reconnect as the same
   machine. A refused or expired sign-in never takes work and never reports
   folders. Removing an approved runner invalidates its token; removal is
   refused while that runner is online.

The built-in runner used by `agentbus up` is the special case. `up` creates an
enrollment token for it and starts `agentbus runner` as a separate process.
It follows the same runner-protocol path as a remote machine. Its own event
record and log are kept separately in the data directory. Restarting the
control process therefore does not kill a turn already running in the built-in
runner. See [`cmd/agentbus/builtin.go`](../cmd/agentbus/builtin.go).

## Registration, reports and liveness

The runner protocol lives under `/api/v0/runner/` in `jobs/`; it is distinct
from the person-facing API in `api/`. A runner registers, takes work, sends
heartbeats, and reports attempt events/results using its runner token. The
enrollment token is only for registration; the runner token is issued to that
runner and is required for its later protocol calls. The server checks the
protocol version at registration and take, so incompatible control and runner
builds do not silently exchange different wire formats.

The capability report is the runner's description of what that host can do.
It includes the machine identity, OS/architecture, installed command-line
harnesses, execution inventory, folders held by that runner, copy strategy
and the result of its execution-wall probe when available. The runner builds
this report locally in [`runner/caps.go`](../runner/caps.go); the wire shape
and validation live in [`queue/caps.go`](../queue/caps.go). A missing field is
not evidence of a capability.

Liveness and capability are separate facts:

- A heartbeat says the runner is still participating in the protocol.
- A capability report says what the runner most recently measured or probed.
- A wall-probe failure can coexist with a recent heartbeat; it does not mean
  the machine is offline.
- A stale or absent report must not be upgraded into a claim that a wall,
  harness or folder is available.

The runner sends heartbeats on the protocol's interval and holds a lease for
each attempt. The timing constants and route contract are in
[`jobs/jobs.go`](../jobs/jobs.go); machine freshness and capability checks are
in [`queue/caps.go`](../queue/caps.go).

## How work reaches the right machine

Every turn is first recorded as a job on control. A runner asks control for a
job through the runner protocol; control does not start a process on the
machine itself. When a job names a machine (`spec.machine`), the queue only
offers it to the runner reporting that machine identity. This is enforced by
the queue's `machineTake` predicate in [`queue/caps.go`](../queue/caps.go).

The owning runner then:

1. Opens or reuses the session's workspace through the configured
   [`isolation.Backend`](../isolation/isolation.go).
2. Starts the requested installed harness through `run/` in that workspace.
3. Sends attempt heartbeats, events and its result back through `jobs/`.
4. Produces a changeset for the work. The changeset is stored as blobs and
   can later be applied by the folder side; the control plane does not open
   the original folder to produce it.

The runner also owns folder jobs for its machine. These use the folder lane,
separate from interactive and delegated turns, so a machine-affine folder
operation is not sent to a different runner just because that runner is idle.
The lane and machine-placement rules are in `queue/` and `jobs/`.

## Workspace and change ownership

`isolation.Backend` is the seam for making and managing a session's copy. It
opens the copy, records checkpoints, computes diffs, restores a checkpoint,
and can update a copy from the current original folder. A session's changes
are represented as a changeset in the `workspace` format; they are not an
instruction for control to edit a path on the runner's machine.

Applying changes is a separate folder-side operation. The runner sends the
changeset through the blob path and asks its folder side to apply it to the
folder reference. That side checks the current folder and reports conflicts
instead of silently overwriting concurrent edits. The source path stays on
the machine that owns it; control sees references and results, not the path's
contents.

The isolation backend is not a claim that every workspace is a virtual
machine. A new isolation backend can be registered behind the interface, but
the current runner and control architecture does not provision a VM or turn
machine management into a cloud-infrastructure manager.

## Credentials and trust boundary

Runners do not receive the person's vendor API credentials. An agent call is
made with a per-attempt stand-in; the control-plane relay validates that
stand-in, adds the real credential for the permitted vendor request, and
records the call. A runner cannot use a token from another attempt or another
session to make an unrelated model call. The relay and token rules are
described at the top of [`jobs/jobs.go`](../jobs/jobs.go).

The control API is authenticated separately from the runner protocol. The
control service listens on loopback by default; when it is exposed on another
address, the API token guards access. A runner calls the control address it
was configured with. Subscription logins remain with the runner that owns
them; API-key model calls use the per-attempt relay described above. See the
sign-in and gateway rules in [AGENTS.md](../AGENTS.md).

## What machine management does not imply

- A pending sign-in is not an enrolled runner and cannot take jobs.
- A runner heartbeat is not proof that every reported capability is healthy.
- A label is not a capability and does not grant a wall or a permission.
- A machine-affine job is not allowed to migrate to a different machine just
  because that machine has spare capacity.
- Removing a runner does not uninstall AgentBus or delete its source folders.
- An isolation backend is not necessarily a VM; the interface alone does not
  provide remote provisioning or disposable-machine lifecycle management.
- Machine resource inventory is not automatically a CPU/memory-aware
  scheduling policy. Scheduling follows the queue's explicit capacity,
  machine-affinity and capability rules.

## Source map

| Concern | Implementation |
| --- | --- |
| Device login, approval, refusal and offline removal | [`jobs/login.go`](../jobs/login.go), `api/runners.go` |
| Runner protocol, tokens, leases and attempt routes | [`jobs/jobs.go`](../jobs/jobs.go) |
| Capability shape, validation and machine-only placement | [`queue/caps.go`](../queue/caps.go) |
| Capability probe and report generation | [`runner/caps.go`](../runner/caps.go) |
| Built-in runner process supervised by `agentbus up` | [`cmd/agentbus/builtin.go`](../cmd/agentbus/builtin.go) |
| Workspace copy/checkpoint/diff interface | [`isolation/isolation.go`](../isolation/isolation.go) |
| Folder ownership and apply operations | `runner/folders.go`, `connector/` |
| Package ownership and cross-package rules | [`AGENTS.md`](../AGENTS.md) |
