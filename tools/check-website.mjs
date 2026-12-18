import assert from 'node:assert/strict';
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

// 以发布目录为站点根目录，同时识别绝对路径、相对路径和带版本的资源。
const root = new URL('../website/', import.meta.url);
const site = new URL('https://www.easydevops.cn/');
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

const robots = read('/robots.txt');
assert(robots.includes('Sitemap: ' + new URL('sitemap.xml', site).href), 'robots.txt 未指向本站地图');
assert(!/^Disallow:\s*\/\s*$/im.test(robots), '官网不应拒绝整站抓取');
const sitemap = read('/sitemap.xml');
const llms = read('/llms.txt');
assert(llms.includes('# EDO (Easy DevOps)'), 'llms.txt 缺少项目标题');
const guides = readdirSync(new URL('guides/', root), { withFileTypes: true })
  .filter(entry => entry.isDirectory()).map(entry => '/guides/' + entry.name + '/');
const paths = ['/', ...guides];
const urls = Array.from(sitemap.matchAll(/<loc>([^<]+)<\/loc>/g), m => m[1]);
assert.deepEqual(urls.sort(), paths.map(p => new URL(p, site).href).sort(), '站点地图必须逐一列出所有规范网址');

const pages = new Map(paths.map(path => [path, read(path + 'index.html')]));
const home = pages.get('/');
assert(home.includes('name="google-site-verification"'), '缺少 Google 公开验证标记');
const titles = new Set();
const descriptions = new Set();
for (const [path, html] of pages) {
  const canonical = new URL(path, site).href;
  assert(llms.includes('(' + canonical + ')'), path + ' 未列入资料索引');
  assert(html.includes('rel="canonical" href="' + canonical + '"'), path + ' 规范地址错误');
  assert(html.includes('property="og:url" content="' + canonical + '"'), path + ' 分享地址错误');
  assert(!html.includes('noindex'), path + ' 页面禁止收录');
  assert.equal(html.match(/<h1\b/g)?.length, 1, path + ' 应有一个主标题');
  const title = html.match(/<title>([^<]+)<\/title>/)?.[1];
  const desc = html.match(/name="description" content="([^"]+)"/)?.[1];
  assert(title && !titles.has(title) && desc && !descriptions.has(desc), path + ' 标题或摘要重复或缺失');
  titles.add(title);
  descriptions.add(desc);
  const metadata = html.match(/<script type="application\/ld\+json">([\s\S]*?)<\/script>/);
  assert(metadata, path + ' 缺少 JSON-LD');
  const graph = JSON.parse(metadata[1])['@graph'];
  const schema = type => graph.find(item => item['@type'] === type);
  if (path === '/') {
    assert.equal(schema('WebSite').url, site.href, '官网网址不一致');
    const project = schema('SoftwareSourceCode');
    assert.equal(project.url, site.href, '开源项目地址不一致');
    assert.equal(project.codeRepository, 'https://github.com/linabellbiu/edo');
    const faq = html.split('id="faq"')[1].split('</section>')[0];
    const visible = Array.from(faq.matchAll(/<summary>([^<]+)<\/summary>\s*<p>(.*?)<\/p>/g),
      m => [m[1], m[2].replace(/<[^>]*>/g, '')]);
    assert(visible.length > 0, '首页缺少可见的常见问题');
    assert.deepEqual(schema('FAQPage').mainEntity.map(q => [q.name, q.acceptedAnswer.text]), visible, '问答与正文不一致');
  } else {
    assert(home.includes('href="' + path + '"'), path + ' 缺少首页入口');
    const article = schema('TechArticle');
    assert.equal(article.url, canonical);
    assert(html.includes('<h1>' + article.headline + '</h1>'), path + ' 指南标题与正文不一致');
    assert.equal(article.description, desc);
    assert.equal(schema('BreadcrumbList').itemListElement.at(-1).item, canonical);
  }
}

const missing = read('/404.html');
assert(missing.includes('noindex'), '404 页面缺少 noindex');
for (const [path, html] of [...pages, ['/404.html', missing]]) {
  for (const [, ref] of html.matchAll(/\b(?:src|href)="([^"]+)"/g)) {
    const url = new URL(ref, new URL(path, site));
    if (url.origin !== site.origin) continue;
    const target = pages.get(url.pathname);
    if (target && url.hash) {
      assert(target.includes('id="' + url.hash.slice(1) + '"'), path + ' 未找到页面锚点 ' + ref);
    }
    if (!target) checkFile(url.pathname);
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
