// Run with node scripts/test_archived_views.cjs /path/to/@vue/compiler-dom
const assert = require('node:assert/strict')
const { execFileSync } = require('node:child_process')
const path = require('node:path')
const vm = require('node:vm')
const { parse } = require(path.resolve(process.argv[2]))
const root = path.resolve(__dirname, '..')

function read(revision, file) {
  return execFileSync('git', ['show', revision + ':' + file], { cwd: root, encoding: 'utf8' })
}

function template(source) {
  const start = source.indexOf('\n<template>') + 1
  const end = source.lastIndexOf('</template>')
  assert.ok(start > 0 && end > start)
  return parse(source.slice(start + '<template>'.length, end))
}

function elements(node, tag) {
  const matches = node.tag === tag ? [node] : []
  for (const child of node.children ?? []) matches.push(...elements(child, tag))
  return matches
}

function directive(node, name, argument) {
  return node.props.find(prop => prop.name === name && prop.arg?.content === argument)
}

const form = 'src/renderer/components/MappingForm.vue'

function pickerSlot(revision, before) {
  const tree = template(read(revision, form))
  const pickers = elements(tree, 'a-popover').filter(node =>
    elements(node, 'template').some(slot => directive(slot, 'slot', 'content')) &&
    elements(node, 'div').some(row => row.props.some(prop => prop.name === 'for' && prop.exp.content.includes('localIPs'))))
  assert.equal(pickers.length, before ? 0 : 1)
  const declarations = read(revision, 'src/renderer/components.d.ts')
  assert.equal(declarations.includes("APopover: typeof import('antdv-next')['Popover']"), !before)
}

function selectionClosesPicker(revision, before) {
  const tree = template(read(revision, form))
  const picker = elements(tree, 'a-popover').find(node => elements(node, 'div').some(row =>
    row.props.some(prop => prop.name === 'class' && prop.value.content.includes('ip-item'))))
  assert.ok(picker)
  assert.equal(directive(picker, 'model', 'open')?.exp.content, before ? undefined : 'ipPopoverOpen')
  const rows = elements(picker, 'div').filter(row => directive(row, 'on', 'click'))
  assert.equal(rows.length, 2)
  for (const row of rows) {
    const handler = new vm.Script(directive(row, 'on', 'click').exp.content)
    const dynamic = row.props.some(prop => prop.name === 'for')
    for (const address of ['192.0.2.1', '198.51.100.17', '::1']) {
      const state = { form: {}, ip: { address }, ipPopoverOpen: true }
      handler.runInNewContext(state)
      assert.equal(state.form.upstreamHost, dynamic ? address : '127.0.0.1')
      assert.equal(state.ipPopoverOpen, before)
    }
  }
}

function providerOrder(revision, before) {
  const main = read(revision, 'src/renderer/main.ts')
  const entry = main.match(/createApp\((\w+)\)/)[1]
  const source = read(revision, 'src/renderer/' + entry + '.vue')
  const providers = elements(template(source), 'ThemeProvider')
  assert.equal(providers.length, 1)
  assert.equal(elements(providers[0], 'GlassConfigProvider').length, before ? 0 : 1)
  if (before) assert.match(source, /const configProps = useGlassTheme\(\)/)
  else {
    const child = elements(providers[0], 'GlassConfigProvider')[0]
    assert.equal(elements(child, 'App').length, 1)
    assert.match(source, /const GlassConfigProvider = defineComponent\(\{\s*setup\([^)]*\)\s*\{\s*const \{ styles \} = useStyles\(\)/)
  }
}

for (const [commit, check] of Object.entries({
  '7f4a5bf': pickerSlot, ce9ce2e: selectionClosesPicker, '6991de6': providerOrder,
})) {
  for (const before of [true, false]) {
    const revision = commit + (before ? '^' : '')
    check(revision, before)
    console.log(revision, check.name, before ? 'old behavior observed' : 'fixed contract verified')
  }
}
