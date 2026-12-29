import test from 'node:test'
import assert from 'node:assert/strict'
import { isVisualizationPath, offlinePage } from '../src/data/visual.ts'

test('SVG and interactive HTML live inside the offline document, not in its parent', () => {
  const code = '<svg><text>本节完</text></svg><script>document.title="updated"</script>'
  const page = offlinePage(code, true)
  assert.equal(page.match(/<iframe /g)?.length, 1)
  assert.ok(page.includes('sandbox="allow-scripts"'))
  assert.ok(!page.includes('allow-same-origin'))
  assert.ok(page.includes("default-src 'none'") && page.includes("form-action 'none'"))
  assert.ok(page.includes('data-mode=&quot;dark&quot;'))
  assert.ok(page.includes('&lt;text&gt;本节完&lt;/text&gt;'))
  assert.ok(!page.includes('<svg>') && !page.includes('<script>document.title="updated"'))
})

test('the preview keeps quotes, entities and nested markup inside srcdoc', () => {
  const page = offlinePage('"><div data-hint="&amp;">Test</div></iframe><iframe src="other">', false)
  assert.equal(page.match(/<iframe/g)?.length, 1)
  assert.equal(page.match(/<\/iframe>/g)?.length, 1)
  assert.ok(page.includes('&amp;amp;') && page.includes('data-mode=&quot;light&quot;'))
})

test('inline HTML accepts the host visual folder and only the matching dated thread', () => {
  assert.ok(isVisualizationPath('/test/visualizations/demo.html','codex:abc'))
  assert.ok(isVisualizationPath('C:\\test\\visualizations\\demo.html','codex:abc'))
  assert.ok(isVisualizationPath('/h/.codex/visualizations/2026/12/29/abc/demo.html','codex:abc'))
  assert.ok(!isVisualizationPath('/h/.codex/visualizations/2026/12/29/other/demo.html','codex:abc'))
  assert.ok(!isVisualizationPath('/h/visualizations/other/data.html','codex:abc'))
  assert.ok(!isVisualizationPath('/h/visualizations/demo.js','codex:abc'))
})
