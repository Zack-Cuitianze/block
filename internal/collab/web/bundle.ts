// bun install --frozen-lockfile && bun run bundle. The Go build needs no JS toolchain.
import { gzipSync } from 'node:zlib'
import { dirname, join } from 'node:path'

process.chdir(import.meta.dir)
const build = await Bun.build({
  entrypoints: ['./app.js', './preview-worker.js'],
  target: 'browser',
  format: 'iife',
  minify: true,
})
if (!build.success) throw new AggregateError(build.logs)
const css = Bun.spawnSync(['bun', 'run', 'tailwindcss', '-i', 'style.css', '--minify'], {
  env: { ...process.env, NO_COLOR: '1' },
})
if (!css.success) throw new Error(css.stderr.toString())

// Keep the license notices with the embedded dependencies, including transitive imports.
const licenses = new Set<string>()
const modules = new Set<string>()
async function notices(name: string) {
  if (modules.has(name)) return
  modules.add(name)
  const dir = dirname(Bun.resolveSync(`${name}/package.json`, import.meta.dir))
  const pkg = await Bun.file(join(dir, 'package.json')).json()
  for (const filename of ['LICENSE', 'LICENSE.md', 'LICENSE.txt', 'License', 'LICENSE-MIT']) {
    const file = Bun.file(join(dir, filename))
    if (await file.exists()) {
      licenses.add((await file.text()).trim())
      break
    }
  }
  for (const dep of Object.keys(pkg.dependencies ?? {})) await notices(dep)
}
const pkg = await Bun.file('package.json').json()
for (const name of [...Object.keys(pkg.dependencies), 'tailwindcss']) await notices(name)
for (const output of build.outputs) {
  const name = output.path.endsWith('preview-worker.js') ? 'preview-worker' : 'client'
  const js = `/*! ${[...licenses].join('\n\n').replaceAll('*/', '* /')} */\n${await output.text()}`
  await Bun.write(`${name}.js.gz`, gzipSync(js, { level: 9 }))
}
await Bun.write('client.css.gz', gzipSync(css.stdout, { level: 9 }))
