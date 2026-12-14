// Run with node --experimental-vm-modules scripts/test_archived_build.mjs.
import assert from 'node:assert/strict'
import { copyFileSync, existsSync, mkdtempSync, mkdirSync, readFileSync, writeFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { execFileSync, spawnSync } from 'node:child_process'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import vm from 'node:vm'
import { stripTypeScriptTypes } from 'node:module'
import { EventEmitter } from 'node:events'

const root = fileURLToPath(new URL('../', import.meta.url))
const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' })
const read = (revision, file) => git('show', revision + ':' + file)
const repository = '/fixture/project with spaces'

// Evaluate the archived script with explicit module imports. Packaging calls
// are recorded, so the historical fs and process operations stay in memory.
async function evaluate(source, globals, imports) {
  const context = vm.createContext(globals)
  const module = new vm.SourceTextModule(source, {
    context,
    initializeImportMeta(meta) { meta.url = 'file:///fixture/project%20with%20spaces/scripts/build-desktop.mjs' },
  })
  await module.link(name => {
    const exports = imports[name]
    assert.ok(exports, 'unexpected import ' + name)
    return new vm.SyntheticModule(Object.keys(exports), function () {
      for (const [key, value] of Object.entries(exports)) this.setExport(key, value)
    }, { context })
  })
  await module.evaluate()
  return module.namespace
}

async function loadConfig(revision, filename) {
  const folder = path.posix.join(repository, path.posix.dirname(filename))
  const paths = { resolve: path.posix.resolve }
  return (await evaluate(read(revision, filename), { __dirname: folder }, {
    'electron-vite': {
      defineConfig: config => config,
      externalizeDepsPlugin: options => ({ name: 'externalize', exclude: options?.exclude ?? [] }),
    },
    '@vitejs/plugin-vue': { default: () => ({ name: 'vue' }) },
    path: paths,
    'node:path': paths,
  })).default
}

async function nativeModules(revision, before) {
  const config = await loadConfig(revision, 'electron.vite.config.ts')
  for (const entry of ['main', 'preload', 'renderer']) {
    const externalized = config[entry].plugins?.some(plugin => plugin.name === 'externalize') ?? false
    assert.equal(externalized, !before && entry !== 'renderer')
  }
}

async function workspaceDependencies(revision, before) {
  const config = await loadConfig(revision, 'apps/desktop/electron.vite.config.ts')
  for (const [entry, packages] of Object.entries({
    main: ['@ngj/server', '@ngj/shared'], preload: ['@ngj/shared'],
  })) {
    const plugin = config[entry].plugins.find(plugin => plugin.name === 'externalize')
    for (const name of packages) assert.equal(plugin.exclude.includes(name), !before)
  }
  const server = config.main.resolve.alias['@ngj/server']
  assert.equal(server, repository + '/packages/server/src' + (before ? '/index.ts' : ''))
}

async function aliases(revision, before) {
  const config = await loadConfig(revision, 'electron-vite.config.ts')
  for (const entry of ['main', 'preload', 'renderer']) {
    const alias = config[entry].resolve?.alias?.['@shared']
    assert.equal(alias, before && entry !== 'renderer' ? undefined : repository + '/src/shared')
  }
}

function configDiscovery(revision, before) {
  const files = git('ls-tree', '--name-only', revision).split('\n')
  const name = 'electron.vite.config.ts'
  assert.equal(files.includes(name), !before)
  assert.equal(JSON.parse(read(revision, 'tsconfig.node.json')).include.includes(name), !before)
}

function abiScripts(revision, before) {
  const scripts = JSON.parse(read(revision, 'package.json')).scripts
  assert.equal(scripts.postinstall, before ? 'electron-rebuild -f -w better-sqlite3' : undefined)
  for (const [runtime, command] of Object.entries({
    electron: 'electron-rebuild -f -w better-sqlite3',
    node: 'npm rebuild better-sqlite3',
  })) assert.equal(scripts['rebuild:' + runtime], before ? undefined : command)
}

async function commandDispatch(revision, before) {
  const source = read(revision, 'scripts/build-desktop.mjs')
  for (const platform of ['win32', 'darwin', 'linux']) {
    for (const target of ['--current', '--win', '--mac']) {
      const calls = []
      await evaluate(source, {
        process: { platform, argv: ['node', 'build', target, '--dir'] },
        console: { log() {} },
      }, {
        'node:path': { dirname: path.posix.dirname, join: path.posix.join },
        'node:url': { fileURLToPath },
        'node:fs': { cpSync() {}, rmSync() {}, existsSync: () => true },
        'node:child_process': { spawnSync(cmd, args, options) {
          calls.push({ cmd, shell: Boolean(options.shell) })
          return { status: 0 }
        } },
      })
      assert.deepEqual(calls.map(call => call.cmd), ['npx', 'pnpm', 'npx'])
      for (const call of calls) assert.equal(call.shell, !before && platform === 'win32')
    }
  }
}

async function logSuiteCleanup(revision, before) {
  const source = stripTypeScriptTypes(read(revision, 'e2e/logs.e2e.test.ts'))
  let cleanup, dataDir
  const calls = []
  const unused = () => { throw new Error('unexpected setup or UI action') }
  const helpers = {
    clickButton: unused, clickNav: unused, expectTrafficEventually: unused, fillInput: unused,
    launchPackagedApp: unused, startUpstreams: unused, waitForText: unused,
    packagedAppInfo: () => ({ dataDir }), stopUpstreams: () => calls.push('stop'),
  }
  await evaluate(source, {}, {
    vitest: { beforeAll() {}, afterAll(fn) { cleanup = fn }, describe() {}, it: unused },
    './helpers': helpers,
    'node:fs': { rmSync(dir, opts) { calls.push([dir, opts.recursive, opts.force]) } },
  })
  for (dataDir of ['/fixture/logs', '/fixture/有 空格/日志', 'C:\\Jump Board\\logs']) {
    calls.length = 0
    if (before) {
      await assert.rejects(cleanup, { name: 'ReferenceError', message: /rmSync is not defined/ })
      assert.deepEqual(calls, ['stop'])
    } else {
      await cleanup()
      assert.deepEqual(calls, ['stop', [dataDir, true, true]])
    }
  }
}

async function portableResources(revision, before) {
  const source = stripTypeScriptTypes(read(revision, 'src/main/paths.ts'))
  for (const segment of ['portable', 'App Files', '工具']) {
    const portable = path.win32.join('D:/', segment)
    const resources = path.win32.join('C:/staging', segment, 'resources')
    const module = await evaluate(source, {
      process: { env: { PORTABLE_EXECUTABLE_DIR: portable }, resourcesPath: resources },
    }, { path: path.win32, fs: { mkdirSync() {} } })
    const paths = module.resolvePaths()
    assert.equal(paths.dataDir, path.win32.join(portable, 'data'))
    assert.equal(paths.bundledNginxDir, path.win32.join(before ? path.win32.join(portable, 'resources') : resources, 'nginx'))
  }
}

async function engineFixture(revision, paths, folder) {
  const cfg = {
    nginxPath: paths.join(folder, 'bundle', 'nginx'),
    prefixDir: paths.join(folder, 'data', 'nginx-home'),
    logDir: paths.join(folder, 'data', 'logs'),
    tempDir: paths.join(folder, 'data', 'temp'),
    confPath: paths.join(folder, 'data', 'nginx.conf'),
  }
  const children = []
  const prefixes = []
  const folders = new Set()
  const source = stripTypeScriptTypes(read(revision, 'src/main/nginx/localEngine.ts'))
  const module = await evaluate(source, { setTimeout: setImmediate, clearTimeout: clearImmediate }, {
    fs: {
      existsSync: name => name === cfg.nginxPath || folders.has(name),
      mkdirSync: name => folders.add(name), writeFileSync() {}, readFileSync() {},
    },
    path: { join: paths.join, dirname: paths.dirname },
    child_process: {
      spawn(executable, args) {
        assert.equal(executable, cfg.nginxPath)
        prefixes.push(args[args.indexOf('-p') + 1])
        const child = new EventEmitter()
        child.kill = () => { child.killed = true }
        children.push(child)
        return child
      },
      execFile(executable, args, done) {
        assert.equal(executable, cfg.nginxPath)
        prefixes.push(args[args.indexOf('-p') + 1])
        done(null, 'ok', '')
      },
    },
  })
  return { engine: new module.LocalNginxEngine(cfg), cfg, children, folders, prefixes }
}

async function enginePaths(revision, before) {
  for (const [paths, root] of [[path.win32, 'D:/工具 space'], [path.posix, '/portable path']]) {
    const { engine, cfg, prefixes, folders } = await engineFixture(revision, paths, root)
    await engine.start()
    assert.equal((await engine.test()).ok, true)
    const bundle = paths.dirname(cfg.nginxPath)
    const redirected = revision.startsWith('e0ec1de') && !before
    const expected = redirected ? cfg.prefixDir : bundle
    assert.deepEqual(prefixes, [expected, expected])
    const hasLogDir = !(revision.startsWith('ee73a93') && before)
    assert.equal(folders.has(paths.join(expected, 'logs')), hasLogDir)
  }
}

async function foldedDiffFixture(revision, before) {
  const diff = await evaluate(stripTypeScriptTypes(read(revision, 'src/shared/diff.ts')), {}, {})
  const suite = read(revision, 'tests/shared/diff.test.ts')
  // Run the archived test bodies with just the assertions they use.
  const runSuite = () => evaluate(suite, {}, {
    '@shared/diff': diff,
    vitest: {
      describe: (_, run) => run(), it: (_, run) => run(),
      expect: actual => ({
        toBe: expected => assert.equal(actual, expected),
        toEqual: expected => assert.deepEqual(Array.from(actual), Array.from(expected)),
      }),
    },
  })
  if (before) {
    await assert.rejects(runSuite, /old\.join is not a function/)
    return
  }
  await runSuite()
  for (let unchanged = 0; unchanged <= 24; unchanged++) {
    for (let context = 0; context <= 5; context++) {
      const prefix = Array.from({ length: unchanged }, (_, i) => 'line-' + i)
      const rows = diff.diffLines([...prefix, 'old'].join('\n'), [...prefix, 'new'].join('\n'))
      const hidden = Math.max(0, unchanged - context)
      const expected = hidden ? [{ type: 'fold', count: hidden }] : []
      for (const text of prefix.slice(hidden)) expected.push({ type: 'same', text })
      expected.push({ type: 'del', text: 'old' }, { type: 'add', text: 'new' })
      assert.deepEqual(JSON.parse(JSON.stringify(diff.foldDiff(rows, context))), expected)
    }
  }
  console.log(revision, 'archived suite and 150 fold/context combinations passed')
}

async function earlyStreamRules(revision, before) {
  const source = read(revision, 'src/main/nginx/confGenerator.ts')
  const { generateFullConf } = await evaluate(stripTypeScriptTypes(source), {}, {})
  const rules = [
    ['tcp', 9001], ['udp', 9002], ['tcp', null], ['http', 8080],
    ['tcp', undefined], ['tcp', 9003], ['https', 8443],
  ].map(([protocol, listenPort], i) => ({
    protocol, listenPort, name: 'rule-' + i, upstreamHost: '127.0.0.1', upstreamPort: 8000 + i,
  }))
  let emptyStreams = 0
  let unexpectedStreams = 0
  let invalidListeners = 0
  for (let mask = 0; mask < 2 ** rules.length; mask++) {
    const rows = rules.map((rule, i) => ({ ...rule, enabled: Boolean(mask & (1 << i)) }))
    const config = generateFullConf(rows, { nginxLogDir: 'logs', nginxTempDir: 'temp' })
    const enabled = rows.filter(row => row.enabled)
    const tcp = enabled.filter(row => row.protocol === 'tcp')
    const stream = /^stream \{$/m.test(config)
    const listeners = Array.from(config.matchAll(/^\s*listen (\S+);$/gm), match => match[1])
    if (/^stream \{\s*\}/m.test(config)) emptyStreams++
    if (stream && tcp.length === 0) unexpectedStreams++
    if (listeners.some(port => port === 'null' || port === 'undefined')) invalidListeners++
    assert.equal(stream, tcp.length > 0 || (before && enabled.some(row => row.protocol === 'udp')))
    assert.equal(/^http \{$/m.test(config), enabled.some(row => ['http', 'https'].includes(row.protocol)))
    const rendered = tcp.filter(row => before || row.listenPort != null)
    assert.deepEqual(listeners, rendered.map(row => String(row.listenPort)))
    assert.deepEqual(Array.from(config.matchAll(/^\s*# mapping: (.+)$/gm), match => match[1]),
      rendered.map(row => row.name))
  }
  assert.equal(emptyStreams, before ? 4 : 24)
  assert.equal(unexpectedStreams, before ? 4 : 0)
  assert.equal(invalidListeners, before ? 96 : 0)
  console.log(revision, '128 masks;', unexpectedStreams, 'unexpected stream blocks;', invalidListeners, 'invalid listener cases;', emptyStreams, 'empty stream blocks')
}

function checkNginxConfig(dir, config, expectedError) {
  writeFileSync(path.join(dir, 'nginx.conf'), config)
  const result = spawnSync('nginx', ['-t', '-e', 'stderr', '-p', dir, '-c', 'nginx.conf'],
    { cwd: dir, encoding: 'utf8' })
  if (result.error) throw result.error
  assert.equal(result.signal, null, result.stderr)
  if (expectedError) {
    assert.notEqual(result.status, 0)
    assert.match(result.stderr, expectedError)
  } else {
    assert.equal(result.status, 0, result.stderr)
  }
  return result.status
}

async function streamAccessLog(revision, before) {
  const load = (name, imports = {}) => evaluate(
    stripTypeScriptTypes(read(revision, 'src/main/nginx/' + name + '.ts')), {}, imports)
  const renderers = await load('renderers')
  const { generateFullConf } = await load('confGenerator', { './renderers': renderers })
  const nginx = spawnSync('nginx', ['-V'], { encoding: 'utf8' })
  const canCheck = nginx.status === 0 && /--with-stream(?:\s|$)/.test(nginx.stderr)
  const dir = mkdtempSync(path.join(tmpdir(), 'jumpboard-stream-'))
  try {
    for (const sub of ['logs', 'temp']) mkdirSync(path.join(dir, sub))
    writeFileSync(path.join(dir, 'mime.types'), '')
    for (let mask = 0; mask < 8; mask++) {
      const rules = ['tcp', 'udp', 'http'].map((protocol, i) => ({
        protocol, enabled: (mask >> i) & 1, listenPort: 20001 + i,
        name: protocol, upstreamHost: '127.0.0.1', upstreamPort: 21000,
      }))
      const config = generateFullConf(rules, {})
      const stream = (mask & 3) !== 0
      assert.equal(config.includes('stream {'), stream)
      assert.equal(config.includes('access_log logs/stream_access.log stream_jump;'), stream && !before)
      if (canCheck) {
        const error = before && stream && /(?:log format is not specified|invalid number of arguments in "access_log")/
        checkNginxConfig(dir, config, error)
      }
    }
    console.log(revision, '8 protocol combinations;', canCheck
      ? (before ? 'nginx -t rejected all 6 stream cases, both controls passed' : 'nginx -t accepted all 8')
      : 'text checks only (static stream module unavailable)')
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
}

async function nginxConfigPaths(revision, before) {
  const source = stripTypeScriptTypes(read(revision, 'src/main/nginx/confGenerator.ts'))
  const module = await evaluate(source, {}, {
    './renderers': {
      renderTcpServer: () => [], renderUdpServer: () => [],
      renderHttpServer: () => [], renderHttpsServer: () => [],
    },
  })
  // A POSIX temp prefix can contain a literal "C:" directory, so the
  // actual nginx lexer can read the generated Windows spellings offline.
  const nginx = process.platform === 'win32' ? null : spawnSync('nginx', ['-v'])
  const canParse = nginx?.status === 0
  if (!canParse) console.log('nginx -t unavailable; checking generated text only')
  for (const segment of ['temp', 'new', '工具', 'app files']) {
    const base = path.win32.join('C:/', segment)
    const opts = { nginxLogDir: base + '\\logs', nginxTempDir: base + '\\temp' }
    const conf = module.generateFullConf([{ enabled: true, protocol: 'http' }], opts)
    const expected = before ? base : 'C:/' + segment
    const sep = before ? '\\' : '/'
    const lines = conf.split('\n').map(line => line.trim())
    for (const [name, file] of Object.entries({
      error_log: 'logs/error.log warn', pid: 'temp/nginx.pid',
      access_log: 'logs/access.log', client_body_temp_path: 'temp/client_body',
      proxy_temp_path: 'temp/proxy',
    })) {
      assert.ok(lines.includes(name + ' ' + expected + sep + file + ';'))
    }
    if (canParse) {
      const dir = mkdtempSync(path.join(tmpdir(), 'jumpboard-nginx-'))
      try {
        for (const subdir of ['logs', 'temp']) {
          mkdirSync(path.join(dir, 'C:', segment, subdir), { recursive: true })
        }
        writeFileSync(path.join(dir, 'mime.types'), '')
        let error
        if (segment.includes(' ')) error = /invalid log level|invalid number of arguments/
        else if (before) error = /failed.*No such file or directory/s
        console.log(revision, segment, 'nginx -t exit', checkNginxConfig(dir, conf, error))
      } finally {
        rmSync(dir, { recursive: true, force: true })
      }
    }
  }
  console.log(revision, 'checked five path directives across four Windows directories')
}

async function staleExit(revision, before) {
  for (const code of [0, 1, null]) {
    const { engine, children } = await engineFixture(revision, path.posix, repository)
    await engine.start()
    await engine.stop()
    await engine.start()
    children[0].emit('exit', code)
    assert.equal(engine.status(), before ? 'stopped' : 'running')
    children[1].emit('exit', 0)
    assert.equal(engine.status(), 'stopped')
  }
}

async function sqliteBinding(revision, before) {
  const source = stripTypeScriptTypes(read(revision, 'packages/server/src/db/connection.ts'))
  for (const present of [false, true]) {
    const candidate = repository + '/better_sqlite3.node'
    const module = await evaluate(source, { __dirname: repository }, {
      'node:path': { join: path.posix.join },
      'node:fs': { existsSync: file => present && file === candidate },
      'better-sqlite3': { default: class { constructor(file, options) { this.binding = options?.nativeBinding } } },
      '../paths': { resolvePaths: () => ({ dbPath: ':memory:', ensureDataDirs() {} }) },
      './migrations': { runMigrations() {} },
    })
    assert.equal(module.openDb().binding, !before && present ? candidate : undefined)
  }
}

async function optimisticToggle(revision, before) {
  const source = stripTypeScriptTypes(read(revision, 'src/renderer/stores/mappings.ts'))
  for (const initial of [0, 1]) {
    for (const requested of [0, 1]) {
      for (const fail of [true, false]) {
        const pending = Promise.withResolvers()
        const module = await evaluate(source, {}, {
          vue: { ref: value => ({ value }) },
          pinia: { defineStore: (name, setup) => setup },
          '@renderer/api/ipc': { api: { updateMapping: () => pending.promise } },
        })
        const store = module.useMappingsStore()
        const item = { id: 'selected', enabled: initial }
        store.list.value = [item]
        const operation = store.toggle(item.id, requested)
        assert.equal(item.enabled, before ? initial : requested)
        if (fail) {
          pending.reject(new Error('write failed'))
          await assert.rejects(operation, /write failed/)
          // Historical counterexample: redundant requests flip the old value on error.
          assert.equal(item.enabled, before ? initial : 1 - requested)
          if (!before && initial === requested) {
            console.log(revision, 'rollback counterexample: initial/requested', initial, 'landed', item.enabled)
          }
        } else {
          pending.resolve()
          await operation
          assert.equal(item.enabled, before ? initial : requested)
        }
      }
    }
  }
}

async function engineFeedback(revision, before) {
  const component = read(revision, 'src/renderer/components/EngineControl.vue')
  const script = component.split('<script setup lang="ts">')[1].split('</script>')[0]
  const source = stripTypeScriptTypes(script) + '\nexport { start, stop, status, busy, error }'
  for (const action of ['start', 'stop']) {
    for (const message of ['', '端口已占用', 'file not found']) {
      const reply = { status: 'stopped', error: message }
      const alerts = []
      const module = await evaluate(source, { defineExpose() {}, alert: msg => alerts.push(msg) }, {
        vue: { ref: value => ({ value }), onMounted() {} },
        '@renderer/api/ipc': { api: { [action + 'Engine']: () => Promise.resolve(reply) } },
      })
      await module[action]()
      assert.equal(module.busy.value, false)
      assert.equal(module.status.value, before ? reply : reply.status)
      assert.equal(module.error.value, before ? '' : message)
      assert.equal(alerts.length, !before && message ? 1 : 0)
      if (alerts.length) assert.ok(alerts[0].includes(message))
    }
  }
}

async function shutdownFailure(revision, before) {
  const source = stripTypeScriptTypes(read(revision, 'src/main/index.ts'))
  await startupFailure(source, before)
  // A queued quit dispatches before-quit again. Drive each pass, including
  // the one that can finally close the database and let Electron exit.
  for (const failures of [0, 1, 2, 3, Infinity]) {
    const handlers = new Map()
    let pending = 1, stops = 0, closes = 0, exits = 0, running = true
    const app = {
      on: (name, handler) => handlers.set(name, handler),
      whenReady: () => new Promise(() => {}),
      quit: () => pending++,
    }
    const engine = {
      status: () => running ? 'running' : 'stopped',
      stop: async () => {
        if (++stops <= failures) throw new Error('stop failed')
        running = false
      },
    }
    await evaluate(source, { console: { error() {} } }, {
      electron: { app, BrowserWindow: class {}, dialog: {} },
      path: { join: path.posix.join },
      './paths': { resolvePaths() {} },
      './db/connection': { openDb() {}, closeDb() { closes++ } },
      './ipc/handlers': { registerIpcHandlers() {} },
      './nginx/engineRegistry': { setActiveEngine() {}, getActiveEngine: () => engine },
      './nginx/localEngine': { LocalNginxEngine: class {} },
      './db/hostRepo': { getDefaultHost() {}, listHosts() {}, createHost() {}, setDefaultHost() {} },
      './db/mappingRepo': { listEnabledMappings() {} },
      './nginx/confGenerator': { generateFullConf() {} },
    })
    for (let pass = 0; pending && pass < 8; pass++) {
      pending--
      let prevented = false
      const result = handlers.get('before-quit')({ preventDefault() { prevented = true } })
      if (before && failures && pass === 0) await assert.rejects(result, /stop failed/)
      else await result
      await new Promise(resolve => setImmediate(resolve))
      if (!prevented) exits++
    }
    const actual = { stops, closes, exits, pending }
    let expected
    if (before && failures) expected = { stops: 1, closes: 0, exits: 0, pending: 0 }
    else if (failures === Infinity) expected = { stops: 8, closes: 0, exits: 0, pending: 1 }
    else expected = { stops: failures + 1, closes: before ? 2 : 1, exits: 1, pending: 0 }
    assert.deepEqual(actual, expected, revision + ' failures=' + failures)
    console.log(revision, 'stop failures=' + failures, actual)
  }
}

async function startupFailure(source, before) {
  const steps = ['paths', 'dirs', 'db', 'hosts', 'create', 'default', 'ipc', 'engineHost',
    'paths', 'listMappings', 'config', 'write', 'publish', 'window', 'load']
  for (let fault = 0; fault <= steps.length + 1; fault++) {
    const calls = [], alerts = [], exits = [], events = []
    const problem = new Error('fixture startup step ' + fault)
    const lateLoad = fault > steps.length
    const step = name => {
      calls.push(name)
      if (calls.length - 1 === fault) throw problem
    }
    let ready
    const app = {
      whenReady: () => ({ then(fn) { ready = fn } }),
      on: name => events.push(name),
      exit: code => { assert.equal(alerts.length, 1); exits.push(code) },
    }
    const host = { id: 'host', type: 'local' }
    const dirs = { bundledNginxDir: '/nginx', nginxConfDir: '/conf', ensureDataDirs: () => step('dirs') }
    await evaluate(source, { Error, __dirname: '/fixture', process: { env: {}, platform: 'darwin' }, console: { error() {} } }, {
      electron: { app, dialog: { showErrorBox: (...args) => alerts.push(args) },
        BrowserWindow: class {
          constructor() { step('window') }
          loadFile() {
            step('load')
            if (!lateLoad) return Promise.resolve()
            const page = Promise.resolve().then(() => { throw problem })
            page.catch(() => {}) // Let the harness observe an ignored rejection without terminating Node.
            return page
          }
        } },
      path: { join: path.posix.join },
      './paths': { resolvePaths() { step('paths'); return dirs } },
      './db/connection': { openDb: () => step('db'), closeDb() {} },
      './ipc/handlers': { registerIpcHandlers: () => step('ipc') },
      './nginx/engineRegistry': { setActiveEngine: () => step('publish'), getActiveEngine() {} },
      './nginx/localEngine': { LocalNginxEngine: class { async writeConf() { step('write') } } },
      './db/hostRepo': { getDefaultHost() { step('engineHost'); return host }, listHosts() { step('hosts'); return [] },
        createHost() { step('create'); return host }, setDefaultHost: () => step('default') },
      './db/mappingRepo': { listEnabledMappings() { step('listMappings'); return [] } },
      './nginx/confGenerator': { generateFullConf() { step('config'); return '' } },
    })
    const failed = fault < steps.length
    if (before && failed) await assert.rejects(ready, err => err === problem)
    else await ready()
    assert.deepEqual(calls, steps.slice(0, fault + 1))
    assert.equal(events.includes('activate'), !failed)
    assert.deepEqual(exits, failed && !before ? [1] : [])
    assert.equal(alerts.length, exits.length)
    if (alerts.length) {
      assert.equal(alerts[0][0], 'Nginx 跳板机启动失败')
      assert.ok(alerts[0][1].includes(problem.message))
    }
  }
  console.log('startup:', steps.length, 'fault positions and one successful launch;', before ? 'errors escaped' : 'dialog and exit(1) verified',
    '; late loadFile rejection leaves activate registered without exit')
}

async function mimeCopies(revision, before) {
  const source = stripTypeScriptTypes(read(revision, 'src/main/index.ts')) + '\nexport { initEngineForDefaultHost }'
  const portable = revision.startsWith('169e48b')
  for (const present of [true, false]) {
    const dir = mkdtempSync(path.join(tmpdir(), 'jumpboard-mime-'))
    try {
      const paths = Object.fromEntries(['dataDir', 'tempDir', 'nginxConfDir', 'bundledNginxDir', 'nginxLogDir']
        .map(key => [key, path.join(dir, key)]))
      for (const folder of Object.values(paths)) mkdirSync(folder)
      const contents = 'types { text/plain txt; }\n'
      if (present) writeFileSync(path.join(paths.bundledNginxDir, 'mime.types'), contents)
      const module = await evaluate(source, { process: { platform: 'darwin' } }, {
        electron: { app: { whenReady: () => new Promise(() => {}), on() {} }, BrowserWindow: class {}, dialog: {} },
        path: { join: path.join },
        fs: { copyFileSync, existsSync },
        'fs-extra': { ensureDirSync: folder => mkdirSync(folder, { recursive: true }), copySync: copyFileSync, pathExistsSync: existsSync },
        './paths': { resolvePaths: () => paths },
        './db/connection': { openDb() {}, closeDb() {} },
        './ipc/handlers': { registerIpcHandlers() {} },
        './nginx/engineRegistry': { setActiveEngine() {}, getActiveEngine() {} },
        './nginx/localEngine': { LocalNginxEngine: class { async writeConf() {} } },
        './nginx/remoteEngine': { RemoteNginxEngine: class {} },
        './db/hostRepo': { getDefaultHost: () => ({ id: 'local', type: 'local' }), listHosts() {}, createHost() {}, setDefaultHost() {} },
        './db/mappingRepo': { listEnabledMappings: () => [] },
        './nginx/confGenerator': { generateFullConf: () => '' },
        './services/healthCheck': { startHealthCheckLoop() {}, stopHealthCheckLoop() {} },
      })
      await module.initEngineForDefaultHost()
      const prefix = portable ? paths.tempDir : path.join(paths.dataDir, 'nginx-home')
      for (const [folder, expected] of [[prefix, present && (!before || !portable)], [paths.nginxConfDir, present && !before]]) {
        const target = path.join(folder, 'mime.types')
        assert.equal(existsSync(target), expected)
        if (expected) assert.equal(readFileSync(target, 'utf8'), contents)
      }
    } finally {
      rmSync(dir, { recursive: true, force: true })
    }
  }
  console.log(revision, 'verified mime.types in runtime and configuration directories for present and absent resources')
}

// Use SQLite's real locking and the archived migration and write paths. Holding
// a writer open makes the interleaving deterministic without timing a thread.
async function replayDatabaseCollision(revision) {
  const { DatabaseSync } = await import('node:sqlite')
  const load = (file, imports = {}) => evaluate(stripTypeScriptTypes(read(revision, file)), {}, imports)
  const { runMigrations } = await load('src/main/db/migrations.ts')
  const { randomUUID } = await import('node:crypto')
  class Database extends DatabaseSync {
    pragma(statement) { return this.exec('PRAGMA ' + statement) }
  }
  async function writer(file) {
    const connection = await load('src/main/db/connection.ts', {
      'better-sqlite3': { default: Database },
      './migrations': { runMigrations },
      '../paths': { resolvePaths() { throw new Error('expected an isolated test path') } },
    })
    connection.__setDbPathForTest(file)
    const db = connection.openDb()
    const repo = await load('src/main/db/hostRepo.ts', {
      crypto: { randomUUID }, './connection': { getDb: connection.getDb },
    })
    return { db, repo, close: connection.closeDb }
  }
  // Run the file-name expressions used by the archived test setup. A change
  // to unique names should stop reproducing the historical collision.
  const filenames = ['hostRepo', 'mappingRepo'].map(suite => {
    const source = read(revision, 'tests/main/db/' + suite + '.test.ts')
    const expression = /^ +dbPath = (.+)$/m.exec(source)
    assert.ok(expression, 'missing db setup in ' + suite)
    return new vm.Script(expression[1])
  })
  const dir = mkdtempSync(path.join(tmpdir(), 'jumpboard-lock-'))
  try {
    for (const [index, tick] of [0, 1, 1735732800000, 4102444800000].entries()) {
      const host = name => ({ name, type: 'local', isDefault: 0, localConfig: null, remoteConfig: null })
      const folder = path.join(dir, String(index))
      mkdirSync(folder)
      const filename = (suite, time) => filenames[suite].runInNewContext({
        Date: { now: () => time }, tmpdir: () => folder, join: path.join,
      })
      const first = await writer(filename(0, tick))
      const same = await writer(filename(1, tick))
      const distinct = await writer(filename(1, tick + 1))
      try {
        first.db.exec('BEGIN IMMEDIATE')
        first.repo.createHost(host('first'))
        assert.throws(() => same.repo.createHost(host('same')), error => error.errcode === 5)
        assert.equal(distinct.repo.createHost(host('distinct')).name, 'distinct')
        first.db.exec('COMMIT')
        assert.equal(same.repo.createHost(host('same')).name, 'same')
        assert.deepEqual(Array.from(distinct.repo.listHosts(), h => h.name), ['distinct'])
        assert.deepEqual(Array.from(same.repo.listHosts(), h => h.name).sort(), ['first', 'same'])
      } finally {
        distinct.close()
        same.close()
        first.close()
      }
    }
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
  console.log(revision, '4 timestamp pairs: overlapping same-file writes returned SQLITE_BUSY (5); distinct-file and serial writes committed')
}

async function testDatabaseIsolation(revision, before) {
  await replayDatabaseCollision(revision)
  const source = read(revision, 'vitest.config.ts')
  const { default: config } = await evaluate(source, { __dirname: repository }, {
    'vitest/config': { defineConfig: value => value },
    '@vitejs/plugin-vue': { default: () => ({}) },
    path: { resolve: path.posix.resolve },
  })
  assert.equal(config.test.include.includes('tests/**/*.test.ts'), true)
  assert.equal(config.test.pool === 'forks' && config.test.poolOptions.forks.singleFork === true, !before)
}

// Exercise the archived singleton with native SQLite connections. Inject the
// migration error after opening the handle, where ownership changes hands.
async function migrationCleanup(revision, before) {
  const { DatabaseSync } = await import('node:sqlite')
  const source = stripTypeScriptTypes(read(revision, 'src/main/db/connection.ts'))
  const failed = []
  const error = new Error('injected migration failure')
  let shouldFail = false
  const db = await evaluate(source, {}, {
    'better-sqlite3': { default: DatabaseSync },
    './migrations': { runMigrations(connection) {
      if (shouldFail) {
        connection.exec('BEGIN IMMEDIATE')
        failed.push(connection)
        throw error
      }
    } },
    '../paths': { resolvePaths() { throw new Error('expected test path') } },
  })
  const dir = mkdtempSync(path.join(tmpdir(), 'jumpboard-migration-'))
  const filename = path.join(dir, 'fixture.sqlite')
  db.__setDbPathForTest(filename)
  try {
    for (let retries = 0; retries <= 8; retries++) {
      shouldFail = true
      for (let i = 0; i < retries; i++) {
        assert.throws(() => db.openDb(), caught => caught === error)
        assert.throws(() => db.getDb(), /DB not opened/)
        const connection = failed.at(-1)
        assert.equal(connection.isOpen, before, 'failed migration retained connection')
        const writer = new DatabaseSync(filename)
        try {
          writer.exec('PRAGMA busy_timeout = 0')
          const write = () => writer.exec('BEGIN IMMEDIATE; COMMIT')
          if (before) {
            assert.throws(write, caught => caught.errcode === 5)
            connection.close() // Release the observed leak before the next trial.
          } else {
            write()
          }
        } finally {
          writer.close()
        }
      }
      shouldFail = false
      const connection = db.openDb()
      assert.equal(connection.prepare('select 1 as value').get().value, 1)
      assert.equal(db.openDb(), connection)
      db.closeDb()
      assert.equal(connection.isOpen, false)
    }
  } finally {
    db.closeDb()
    for (const connection of failed) if (connection.isOpen) connection.close()
    rmSync(dir, { recursive: true, force: true })
  }
  console.log(revision, '36 failed migrations;', before ? '36 blocked writers' : '36 successful writers')
}

for (const [commit, check] of Object.entries({
  e444ae9: migrationCleanup, cc887c4: earlyStreamRules, '777a709': logSuiteCleanup,
  af92f28: foldedDiffFixture, '9aae2e0': streamAccessLog, fc56c9a: testDatabaseIsolation, '315d718': mimeCopies, 'c29aea3': shutdownFailure, '9bc53d6': engineFeedback, '9bc5c9d': sqliteBinding, '3e435c3': optimisticToggle, '169e48b': portableResources, '3e1dcbc': staleExit, e0ec1de: enginePaths, ee73a93: enginePaths,
  '006b00e': nativeModules, '45e648c': workspaceDependencies, '52444c1': aliases, ad8ca64: configDiscovery, dd23c51: abiScripts, de4a75d: commandDispatch,
})) {
  for (const before of [true, false]) {
    const revision = commit + (before ? '^' : '')
    if (commit === '169e48b') await mimeCopies(revision, before)
    if (commit === 'ee73a93') await nginxConfigPaths(revision, before)
    await check(revision, before)
    console.log(revision, check.name, before ? 'old behavior observed' : 'fixed contract verified')
  }
}
