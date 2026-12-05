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
import { readFileSync, writeSync } from 'node:fs'
import { spawn } from 'node:child_process'
import { constants } from 'node:os'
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
  await SandboxManager.initialize(config)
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
