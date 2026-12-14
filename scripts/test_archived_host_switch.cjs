// node scripts/test_archived_host_switch.cjs <dependency root from the archived lock> <jsdom module path>
const assert = require('node:assert/strict')
const { execFileSync } = require('node:child_process')
const { createRequire } = require('node:module')
const path = require('node:path')
const locked = createRequire(path.resolve(process.argv[2], 'package.json'))
const { JSDOM } = require(path.resolve(process.argv[3]))
const dom = new JSDOM('<main></main>')
for (const key of ['window', 'document', 'Element', 'SVGElement']) global[key] = dom.window[key]
const vue = locked('vue')
const compiler = locked('@vue/compiler-sfc')
const ts = locked('typescript')
const root = path.resolve(__dirname, '..')
const source = (rev, file) => execFileSync('git', ['show', rev + ':' + file], { cwd: root, encoding: 'utf8' })

async function check(revision, expectedLoads) {
  const deps = JSON.parse(source(revision, 'package-lock.json')).packages
  for (const [name, version] of [['vue', vue.version], ['@vue/compiler-sfc', compiler.version], ['typescript', ts.version]]) {
    assert.equal(version, deps['node_modules/' + name].version)
  }
  const file = 'src/renderer/App.vue'
  const { descriptor, errors } = compiler.parse(source(revision, file), { filename: file })
  assert.deepEqual(errors, [])
  const script = compiler.compileScript(descriptor, { id: 'host-switch', inlineTemplate: true })
  const code = ts.transpileModule(script.content, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true },
  }).outputText
  const ids = ['local', '远端 A', 'remote-2', 'node:3']
  const loads = []
  const hosts = vue.reactive({
    currentHostId: null, hosts: ids.map(id => ({ id, name: id })),
    async load() { this.currentHostId = ids[0] },
  })
  const mappings = { async load(id) { loads.push(id) } }
  const exports = {}
  new Function('exports', 'require', code)(exports, id => {
    if (id === 'vue') return vue
    if (id === '@renderer/stores/hosts') return { useHostsStore: () => hosts }
    if (id === '@renderer/stores/mappings') return { useMappingsStore: () => mappings }
    assert.ok(id.startsWith('@renderer/components/'), id)
    return { render: () => null }
  })
  const app = vue.createApp(exports.default)
  app.mount('main')
  try {
    await new Promise(resolve => setImmediate(resolve))
    // 首次加载同时触发 mounted 和 watch，两版都有这个独立反例。
    assert.deepEqual(loads, [ids[0], ids[0]])
    const select = document.querySelector('select')
    async function choose(id) {
      select.value = id
      select.dispatchEvent(new dom.window.Event('change', { bubbles: true }))
      await vue.nextTick()
      assert.equal(hosts.currentHostId, id)
    }
    for (const from of ids) {
      if (hosts.currentHostId !== from) await choose(from)
      for (const to of ids.filter(id => id !== from)) {
        loads.length = 0
        await choose(to)
        assert.deepEqual(loads, Array(expectedLoads).fill(to))
        await choose(from)
      }
    }
    console.log(revision, '12 directed switches;', expectedLoads, 'load(s) per switch; 2 initial loads')
  } finally { app.unmount() }
}

async function main() {
  try {
    await check('3e435c3^', 2)
    await check('3e435c3', 1)
  } finally { dom.window.close() }
}
main().catch(err => { console.error(err); process.exitCode = 1 })
