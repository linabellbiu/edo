import assert from 'node:assert/strict';
import { readFileSync, statSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

// 以发布目录为站点根目录，同时识别绝对路径、相对路径和带版本的资源。
const root = new URL('../website/', import.meta.url);
const site = new URL(process.argv[2] || 'https://edo-2ub.pages.dev/');
const files = new Set();

function checkFile(path) {
  const file = new URL('.' + path, root);
  assert(file.href.startsWith(root.href), '资源路径超出官网目录');
  const info = statSync(fileURLToPath(file));
  assert(info.isFile() && info.size > 0, path + ' 为空或不是文件');
  files.add(path);
  return file;
}

function read(path) {
  return readFileSync(checkFile(path), 'utf8');
}

checkFile('/_headers');
assert(read('/robots.txt').includes('Sitemap: ' + new URL('sitemap.xml', site).href), 'robots.txt 未指向本站地图');
assert(read('/sitemap.xml').includes('<loc>' + site.href + '</loc>'), '站点地图缺少首页');
const llms = read('/llms.txt');
assert(llms.includes('# EDO (Easy DevOps)') && llms.includes(site.href), 'llms.txt 缺少项目标题或官网地址');

const home = read('/index.html');
const missing = read('/404.html');
assert(missing.includes('noindex'), '404 页面缺少 noindex');
assert(home.includes('rel="canonical" href="' + site.href + '"'), '首页 canonical 地址不一致');
assert(home.includes('property="og:url" content="' + site.href + '"'), '分享地址不一致');
const metadata = home.match(/<script type="application\/ld\+json">([\s\S]*?)<\/script>/);
assert(metadata, '缺少 JSON-LD');
const graph = JSON.parse(metadata[1])['@graph'];
assert(graph.some(item => item['@type'] === 'SoftwareApplication' && item.url === site.href), '缺少官网应用信息');

for (const html of [home, missing]) {
  const ids = new Set(Array.from(html.matchAll(/\bid="([^"]+)"/g), match => match[1]));
  for (const [, ref] of html.matchAll(/\b(?:src|href)="([^"]+)"/g)) {
    if (ref.startsWith('#')) {
      assert(ids.has(ref.slice(1)), '未找到页面锚点 ' + ref);
      continue;
    }
    const url = new URL(ref, site);
    if (url.origin !== site.origin) continue;
    checkFile(url.pathname === '/' ? '/index.html' : url.pathname);
  }
}

// 官网和控制台独立打包，避免同一套标志在两个入口出现偏差。
for (const asset of ['edo', 'edo-dark', 'edo-lockup', 'edo-lockup-dark']) {
  const path = '/assets/' + (asset === 'edo' ? 'edo-logo' : asset) + '.svg';
  const shared = new URL('../web/public/branding/' + asset + '.svg', import.meta.url);
  assert(files.has(path), '官网未使用品牌资源 ' + path);
  assert.equal(read(path), readFileSync(shared, 'utf8'), path + ' 与控制台标志不一致');
}
console.log('官网校验通过，已检查 %d 个文件。', files.size);
