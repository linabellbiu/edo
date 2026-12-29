import type { GuideSummary } from '@/api/assistant'
import { menuNavigation } from '@/router/navigation'

// 只允许手册定位已登记、当前用户可见的管理页。
export function manualDestination(path: string, showHidden: boolean, canAny: (permissions: string[]) => boolean) {
  return menuNavigation(showHidden).find(item => item.path === path && canAny(item.permissions))
}

export function filterGuides(items: GuideSummary[], query: string, current: string) {
  const text = query.trim().toLowerCase()
  const words = text.split(/\s+/)
  return items.map(item => {
    const title = item.title.toLowerCase(), keywords = item.keywords.toLowerCase()
    let score = 0
    if (text) {
      for (const word of words) {
        if (title.includes(word)) score += 20
        else if (keywords.includes(word)) score += 10
      }
      for (const key of new Set(keywords.split(/\s+/))) {
        if (key.length > 1 && /\p{Script=Han}/u.test(key) && text.includes(key)) {
          score += key.length + (key.length >= 4 && title.includes(key) ? 10 : 0)
        }
      }
    }
    return { item, score }
  }).filter(hit => !text || hit.score > 0)
    .sort((a, b) => b.score - a.score || Number(b.item.path === current) - Number(a.item.path === current))
    .map(hit => hit.item)
}

const anchors: Record<string, string> = {
  'model-url': '[data-kit-model="URL"]',
  'model-name': '[data-kit-model="Model"]',
  'model-key': '[data-kit-model="Key"]',
  'model-test': '[data-kit-model="Test"]',
  'model-enable': '[data-kit-model="Enable"]',
  'model-save': '[data-kit-model="Save"]',
  project: '.vben-header .project-selector',
  nav: '.vben-navigation .ant-menu-item-selected',
  filters: '.vben-content .page-toolbar-filters',
  actions: '.vben-content .page-toolbar-actions',
  tabs: '.vben-content .ant-tabs-nav, .vben-content .ant-segmented',
  list: '.vben-content .ant-table-thead, .vben-content .ant-list',
  dialog: '.ant-drawer-open .ant-drawer-header, .ant-modal-wrap .ant-modal-header',
}

// page 为纯文字步骤。只通过固定选择器取元素位置，不读表单、不触发操作。
export function manualSelector(target: string) {
  if (target === 'page' || !/^[a-z][a-z0-9-]{0,63}$/.test(target)) return ''
  return Object.hasOwn(anchors, target) ? anchors[target]! : '[data-kit-id="' + target + '"]'
}

export function guideText(text: string) {
  return text.replace(/\*\*([^*]+)\*\*/g, '$1').replace(/\x60([^\x60]+)\x60/g, '$1')
}
