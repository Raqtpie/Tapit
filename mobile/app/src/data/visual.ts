// The host document lives only inside an opaque-origin sandbox. It can
// report one number for layout. Neither the iframe nor its parent has a
// native message bridge. Native views also reject external navigation.
export function offlinePage(source: string, dark: boolean) {
  const theme = dark
    ? '--foreground:#eeeef1;--muted-foreground:#adadb5;--background:#1c1c1f;--border:#424247'
    : '--foreground:#202124;--muted-foreground:#68686f;--background:#fff;--border:#dedee4'
  const policy = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
    "img-src data: blob:; font-src data:; media-src data: blob:; form-action 'none'; base-uri 'none'"
  const inner = `<!doctype html><html data-mode="${dark ? 'dark' : 'light'}"><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="${policy}">
<meta name="viewport" content="width=device-width,initial-scale=1">
<style>
:root{${theme};color-scheme:${dark ? 'dark' : 'light'};--color-text-primary:var(--foreground);--color-text-secondary:var(--muted-foreground);--color-background-primary:var(--background);--color-border-tertiary:var(--border);--font-sans:system-ui,sans-serif;--font-mono:monospace}
html,body{margin:0;padding:0;color:var(--foreground);font:14px/1.45 var(--font-sans)}
body{display:flow-root;overflow-wrap:anywhere}
body>svg{width:100%;height:auto;display:block}
img,svg,canvas{max-width:100%}
input[type=range]{display:block;box-sizing:border-box;max-width:100%;margin-inline:0;accent-color:var(--foreground);touch-action:pan-y}
button,input,select,textarea{font:inherit}
</style>
<script>
addEventListener('DOMContentLoaded',()=>{
  const measure=()=>parent.postMessage(Math.ceil(document.body.getBoundingClientRect().height),'*');
  if(window.ResizeObserver)new ResizeObserver(measure).observe(document.body);
  measure();addEventListener('load',measure);addEventListener('resize',measure)
})
</script>
${source}`
  const safe = inner.replace(/&/g,'&amp;').replace(/"/g,'&quot;').replace(/</g,'&lt;').replace(/>/g,'&gt;')
  return `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<style>html,body,iframe{height:100%;width:100%;padding:0;margin:0;border:0;display:block}</style>
<script>
addEventListener('message',event=>{
  if(event.source!==frames[0]||!Number.isSafeInteger(event.data)||event.data<=0)return;
  const title='height-'+Math.min(1200,event.data);
  if(document.title!==title)document.title=title
})
</script>
<iframe sandbox="allow-scripts" referrerpolicy="no-referrer" srcdoc="${safe}"></iframe>`
}

// The host must still provide a file handle for this exact message. Codex
// uses a flat directory for some chats and a dated thread root for others.
export function isVisualizationPath(uri: string, session: string) {
  const path = uri.replace(/\\/g, '/')
  if (/\/visualizations\/[^/]+\.html$/i.test(path)) return true
  const owner = /\/visualizations\/\d{4}\/\d{2}\/\d{2}\/([^/]+)\/[^/]+\.html$/i.exec(path)
  return !!owner && session === 'codex:' + owner[1]
}
