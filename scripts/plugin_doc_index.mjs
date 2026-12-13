import {readFile, readdir} from 'node:fs/promises';
import {join} from 'node:path';

// Keep the public snapshot deterministic on machines without sibling plugin repos.
// Store metadata and bundled manifests are versioned in this checkout. The runtime
// supplements them with the actual manifest of each installed plugin.
export async function pluginIndex(root, locale, facts) {
  const read = async (...parts) => JSON.parse(await readFile(join(root,...parts), 'utf8'));
  const store = await read('store','store-index.json');
  const blocked = new Set(await read('store','blocklist.json'));
  const apps = new Map();
  for (const app of [...store.apps,...(store.system_apps ?? [])]) {
    if (!blocked.has(app.id) && !apps.has(app.id)) apps.set(app.id,app);
  }
  const base = 'internal/plugins';
  const dirs = ['collaboration'];
  for (const sub of ['preinstalled','shells']) {
    for (const d of await readdir(join(root,base,sub), {withFileTypes:true})) {
      if (d.isDirectory()) dirs.push(`${sub}/${d.name}`);
    }
  }
  for (const dir of dirs) {
    const m = await read(base,dir,'manifest.json');
    apps.set(m.id,{...m,bundled:true});
  }
  const zh = locale.lang==='zh';
  const rows = [...apps.keys()].sort().map(id=>{
    const m=apps.get(id);
    const keys = [...Object.keys(m.contributes ?? {}),...(m.surfaces ?? []),...(m.permissions ?? [])];
    const origin = m.bundled ? (zh?'内嵌':'Bundled') : m.repo;
    return `| \`${id}\` | ${origin} | ${keys.map(k=>'`'+k+'`').join(', ') || '—'} |`;
  });
  const intro=zh?'由商店快照、内嵌清单和 Go 源码生成。商店只提供部分字段，当前安装的完整声明查 `get_plugin_status`。':'Generated from the store snapshot, bundled manifests and Go source. Store entries expose partial fields. Use `get_plugin_status` for the installed manifest.';
  const heading=zh?'## 自动生成的能力索引':'## Generated capability index';
  const columns=zh?'| 插件 | 来源 | 已知扩展点、页面与声明权限 |':'| Plugin | Source | Known contributions, surfaces and permissions |';
  return [heading,'',intro,'',columns,'| --- | --- | --- |',...rows,'',`\`contributes\` · ${facts.contributes_keys.map(k=>'`'+k+'`').join(', ')}`,''].join('\n');
}

export function agentIndex(locale, modules) {
  const zh=locale.lang==='zh';
  const base=locale.siteBase;
  const home=base.slice(0,-8);
  const rows=modules.map(path=>`- [${path.slice(0,-3)}](${base}/${path})`);
  return [zh?'# Block 插件开发':'# Block plugin development','',`- [${zh?'从这里开始':'Start here'}](${home}/plugin-dev-for-ai.md)`,...rows,`- [TypeScript](https://docs.block.cooool.top/plugins/reference/block-plugin.d.ts)`, '- [GitHub](https://github.com/eachann1024/block)',''].join('\n');
}
