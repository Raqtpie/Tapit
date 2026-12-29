// The Mod loader checks that every reference to the $ context resolves to
// a file-local function. Keep top-level declarations and their names intact.
// Source modules use only one-line named imports and a trailing export list.
import { readFile, readdir, rename, unlink, writeFile } from 'node:fs/promises'
import { pathToFileURL } from 'node:url'

const src = new URL('./src/', import.meta.url)
const target = new URL('./register.js', import.meta.url)
const read = async file => (await readFile(file, 'utf8')).replace(/\r\n/g, '\n')
const units = [
  'state', 'transport', 'binding', 'plans', 'permissions', 'catalog', 'effort', 'models',
  'progress', 'suggested', 'historyImages', 'history', 'creation', 'management', 'questions', 'review', 'native', 'tasks', 'panel', 'composer', 'commands', 'heartbeat',
  'inputs', 'checks', 'classic', 'session', 'deltas', 'telemetry', 'stream', 'hooks',
]

export async function assemble() {
  const output = ['// Generated from src/hooks.mjs by node build.mjs. Edit the sources in src/.']
  const files = new Set(await readdir(src))
  const exports = new Map(), imports = []
  for (const unit of units) {
    const file = unit + '.mjs'
    if (!files.delete(file)) throw Error('Missing or repeated module ' + file)
    const lines = (await read(new URL(file, src))).trim().split('\n')
    while (lines[0]?.startsWith('import ')) {
      const match = /^import \{ (\w+(?:, \w+)*) \} from '\.\/(\w+)\.mjs'$/.exec(lines.shift())
      if (!match) throw Error('Expected a named local import in ' + file)
      for (const symbol of match[1].split(', ')) imports.push({ file, symbol, from: match[2] })
    }
    if (unit !== 'hooks') {
      const match = /^export \{ (\w+(?:, \w+)*) \}$/.exec(lines.pop())
      if (!match) throw Error('Expected a named export list in ' + file)
      for (const symbol of match[1].split(', ')) {
        if (exports.has(symbol)) throw Error('Repeated module export ' + symbol)
        exports.set(symbol, unit)
      }
    }
    if (lines[0] === '') lines.shift()
    const body = lines.join('\n').trimEnd()
    const entry = 'export function register(on) {'
    const hooks = unit === 'hooks'
    if (hooks && !body.startsWith(entry) || /^\s*(?:import|export)\b/m.test(hooks ? body.slice(entry.length) : body))
      throw Error('Unsupported module declaration in ' + file)
    output.push('// src/' + file + '\n' + body)
  }
  for (const { from, symbol, file } of imports) {
    if (exports.get(symbol) !== from) throw Error('Unresolved import ' + symbol + ' in ' + file)
  }
  for (const file of files) if (file.endsWith('.mjs')) throw Error('Unlisted module ' + file)
  const result = output.join('\n\n') + '\n'
  if (result.split('__TAPIT_SETTINGS__').length !== 2) throw Error('Expected exactly one settings placeholder')
  return result
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  const module = await assemble()
  if (process.argv.length === 3 && process.argv[2] === '--check') {
    if (await read(target) !== module) throw Error('Run node build.mjs to update register.js')
  } else if (process.argv.length === 2) {
    const temporary = new URL('./.register-' + process.pid + '.tmp', import.meta.url)
    await writeFile(temporary, module, { flag: 'wx', mode: 0o600 })
    try { await rename(temporary, target) }
    catch (error) { await unlink(temporary); throw error }
  } else throw Error('Usage: node build.mjs [--check]')
}
