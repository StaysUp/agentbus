// AgentBus's wall launcher: runs one command inside an srt wall, by srt's
// library, with the settings AgentBus wrote for it.
//
//   node launch.mjs <srt's dist/index.js> <settings.json> <starter> -- <command> [args...]
//
// The starter is the agentbus binary: inside the wall, run as
// `<starter> wall-start <command> [args...]`, it becomes the command by a
// plain execve (package wall, Start).
//
// Why not `srt --settings`: srt 0.0.83's CLI refuses a settings file without
// network.allowedDomains and network.deniedDomains, and any allowedDomains
// list, an empty one too, sends every connection through srt's filtering
// proxy. Copy's network is open, which only the library gives: with no
// allowedDomains, SandboxManager.wrapWithSandbox sets no network rule and no
// proxy (sandbox-manager.ts, hasNetworkConfig). Claude Code does the same in
// its unfiltered mode: it passes allowedDomains undefined to the library.
//
// The command's output never passes through this process. The runner's own
// stdout and stderr go to the starter as two more descriptors (3 and 4),
// and the starter puts them on 1 and 2 just before it becomes the command
// (package wall, Start). Until then the wall's stdout and stderr go nowhere:
// what sandbox-exec, bwrap and the wall's shell print as they start can
// name paths, and the runner records what it reads. So the command writes
// straight to the runner, however much and however slowly it is read, and
// nothing of the wall's own start-up can reach it. (Forwarding the output
// through this process lost its end when the reader was slow: found in
// review 2026-11-29, t_f7f7177fbdaec80a, after two rounds of findings in
// what the forwarding held back.)
//
// On macOS the wall's refused writes are kept: srt's own log monitor reads
// the kernel's deny lines of this wall (its log tag, so no other wall's),
// and each new one is appended, as srt's own one-line text, to the file
// "refused" beside the settings, at most refusedMax lines. The monitor's
// log stream starts on its own time and its lines come a moment after the
// write, so the launcher makes one refused write of its own (a canary, in
// the wall's own folder, which the wall never lets be written) before the
// command and again after it, and waits for each to be seen, at most
// canaryWait: from the first, the monitor is reading; at the second,
// everything the command did before it has been read. The canary's own
// lines are not kept, and only write denials count toward refusedMax (the
// runner reads nothing else). It is best effort: srt 0.0.83's monitor takes
// one deny line from each chunk of the log it reads, so two refusals that
// arrive together keep only the first, and the end canary cannot say
// otherwise (found in review 2026-12-07). The runner reads
// it once the command has ended (package wall, Refusals) and records each.
// The command never sees it: the file is in the wall's own folder, which
// the wall does not let it write or read. On Linux nothing is kept: srt's
// Linux monitor needs Unix sockets closed, which Copy keeps open. The gap
// is accepted (2026-12-07): the write is still refused, and no weaker
// signal (a tool's error text) stands in for the record.
//
// A failure is one fixed line on stderr and a failed exit, so the turn ends
// failed, and the command never runs without the wall. The line never
// quotes an error: Node's own messages name paths (found in review
// 2026-11-28). The starter says on a descriptor of its own (5) that it has
// the output, and from then on what is said is its or the command's.
//
// Nothing else this process writes goes anywhere: not its own words, not
// srt's library's (its debug lines name socket and profile paths), not a
// warning of Node's. process.stdout and process.stderr are replaced before
// anything reads them: Node.js opens the real ones without blocking, on the
// description the command writes through too, and a command then loses
// what it writes faster than the runner reads. SRT_DEBUG, which turns srt's
// debug lines on, is taken out of the environment (found in review
// 2026-11-28, t_5126b3e984148cd2).
import { appendFileSync, readFileSync, writeSync } from 'node:fs'
import { spawn } from 'node:child_process'
import { constants } from 'node:os'
import { dirname, join } from 'node:path'
import { Writable } from 'node:stream'
import { pathToFileURL } from 'node:url'

for (const name of ['stdout', 'stderr']) {
  const nowhere = new Writable({ write: (chunk, encoding, done) => done() })
  Object.defineProperty(process, name, { value: nowhere, configurable: true, enumerable: true })
}
const say = line => {
  try {
    writeSync(2, line + '\n')
  } catch {}
}
delete process.env.SRT_DEBUG
const notStarted = 'agentbus wall: srt could not start the wall'
// refusedMax bounds the refused writes kept per command; canaryWait is the
// most milliseconds a canary is waited for.
const refusedMax = 1000
const canaryWait = 3000
// writeDeny is srt's text of one kernel deny of a write, as the runner reads
// it (package wall, denyLine): "process(pid) deny(n) file-write-... path".
const writeDeny = /^.+?\(\d+\) deny\(\d+\) file-write[a-z-]* \//
const noCommand = 'agentbus wall: the command could not start in the wall'
for (const event of ['uncaughtException', 'unhandledRejection']) {
  process.on(event, () => {
    say(notStarted)
    process.exit(1)
  })
}

const [lib, settings, starter, dashes, ...argv] = process.argv.slice(2)
if (!lib || !settings || !starter || dashes !== '--' || argv.length === 0) {
  say('agentbus wall: usage: launch.mjs <srt index.js> <settings.json> <starter> -- <command> [args...]')
  process.exit(1)
}

// One POSIX single-quoted word each: srt runs the line with a shell.
const quote = s => "'" + s.replaceAll("'", "'\\''") + "'"

let child
let stopping = null
for (const sig of ['SIGTERM', 'SIGINT', 'SIGHUP']) {
  process.on(sig, () => {
    stopping = sig
    if (child) child.kill(sig)
    else process.exit(128 + constants.signals[sig])
  })
}

try {
  const { SandboxManager } = await import(pathToFileURL(lib).href)
  const config = JSON.parse(readFileSync(settings, 'utf8'))
  const monitor = process.platform === 'darwin' && typeof SandboxManager.getSandboxViolationStore === 'function'
  await SandboxManager.initialize(config, undefined, monitor)
  const canaryPath = join(dirname(settings), 'canary')
  if (monitor) {
    const store = SandboxManager.getSandboxViolationStore()
    keepRefused(store, join(dirname(settings), 'refused'), canaryPath)
    await canary(SandboxManager, store, canaryPath + '-start')
  }
  // Inside the wall the shell starts the starter, which becomes the
  // command. Descriptors: 0 as it is; 1 and 2 nowhere; 3 and 4 this
  // process's own stdout and stderr; 5 a pipe the starter writes one byte to
  // when it has put 3 and 4 on 1 and 2.
  const inner = 'exec ' + [starter, 'wall-start', ...argv].map(quote).join(' ')
  const line = await SandboxManager.wrapWithSandbox(inner)
  if (stopping) process.exit(128 + constants.signals[stopping])
  child = spawn(line, { shell: true, stdio: ['inherit', 'ignore', 'ignore', 1, 2, 'pipe'] })
  let started = false
  const status = child.stdio[5]
  status.on('data', () => {
    started = true
  })
  status.on('error', () => {})
  // The starter's byte, before an exit that came first; never waited for
  // long, since a process the wall left may hold the pipe open.
  const told = Promise.race([
    new Promise(resolve => status.on('close', resolve)),
    new Promise(resolve => child.on('exit', () => setTimeout(resolve, 500))),
  ])
  child.on('error', () => {
    say(noCommand)
    process.exit(1)
  })
  child.on('exit', async (code, signal) => {
    await told
    // The kernel's last deny lines reach the monitor a moment after the
    // write: a canary after them says the monitor has read that far.
    if (monitor) await canary(SandboxManager, SandboxManager.getSandboxViolationStore(), canaryPath + '-end')
    SandboxManager.cleanupAfterCommand()
    if (!started) {
      say(noCommand)
      process.exit(code || 1)
    }
    process.exit(signal ? 128 + (constants.signals[signal] ?? 0) : (code ?? 1))
  })
} catch (err) {
  say(notStarted)
  process.exit(1)
}

// canary makes one write in the wall that the wall refuses, to path, and
// resolves once srt's store has a violation naming path, or after
// canaryWait. Any failure only ends the wait. The timer is not unref'd:
// with the monitor gone and the canary's child ended, nothing else may keep
// Node running, and it would end before the command's exit code is passed
// on (found in review 2026-12-07). Whichever wins, the timer and the
// subscription go.
async function canary(manager, store, path) {
  let timer
  let stop = () => {}
  try {
    const line = await manager.wrapWithSandbox(': > ' + quote(path))
    const seen = new Promise(resolve => {
      stop = store.subscribe(list => {
        if (list.some(v => String(v.line ?? '').includes(path))) resolve()
      })
    })
    spawn(line, { shell: true, stdio: 'ignore' }).on('error', () => {})
    await Promise.race([seen, new Promise(resolve => { timer = setTimeout(resolve, canaryWait) })])
  } catch {} finally {
    clearTimeout(timer)
    try {
      stop()
    } catch {}
  }
}

// keepRefused appends each new write violation srt's store takes to file,
// one line each, at most refusedMax, but the canary's. A read denial or a
// Mach lookup is not kept and does not count: the runner reads only writes,
// and a turn's reads must not use up the limit before its first write
// refusal (found in review 2026-12-07). The store hands its last
// 100 on each new one; its total count says how many of them are new.
function keepRefused(store, file, canaryPath) {
  let seen = 0
  let kept = 0
  store.subscribe(list => {
    const total = store.getTotalCount()
    const fresh = list.slice(Math.max(0, list.length - (total - seen)))
    seen = total
    for (const v of fresh) {
      if (kept >= refusedMax) return
      const text = String(v.line ?? '')
      if (text.includes(canaryPath) || !writeDeny.test(text)) continue
      kept++
      try {
        appendFileSync(file, JSON.stringify({ line: text }) + '\n', { mode: 0o600 })
      } catch {}
    }
  })
}
