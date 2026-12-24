import { originalLabel } from './entry-i18n.js'

const paths = {
  ask: 'M12 4H7a4 4 0 0 0-4 4v13l4-3h9a4 4 0 0 0 4-4v-2M7 10h5m-5 4h8M18 2c.5 3 1 3.5 4 4-3 .5-3.5 1-4 4-.5-3-1-3.5-4-4 3-.5 3.5-1 4-4Z',
  layers: 'm12 3 10 5-10 5L2 8Zm-10 9 10 5 10-5M2 16l10 5 10-5',
  shield: 'M12 2.5 4 6v5c0 5 3 8 8 10.5 5-2.5 8-5.5 8-10.5V6Zm-3.5 9.2 2.5 2.5 4.5-5',
  chart: 'M4 19.5h16M6 16v-5m6 5V4m6 12V8',
  warning: 'M10.5 4a1.75 1.75 0 0 1 3 0l8.2 14a1.7 1.7 0 0 1-1.5 2.5H3.8A1.7 1.7 0 0 1 2.3 18ZM12 9v4m0 3h.01',
  panelOpen: 'M4 4h16a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1Zm5 0v16m5-11 3 3-3 3',
  panelClose: 'M4 4h16a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1Zm5 0v16m8-11-3 3 3 3',
  back: 'M20 12H4m7-7-7 7 7 7',
  forward: 'M4 12h16m-7-7 7 7-7 7',
  chevron: 'm4 8 8 8 8-8',
  chevronRight: 'm9 5 7 7-7 7',
  info: 'M12 11v5m0-8h.01M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z',
  tick: 'm5 12 4 4L19 6',
  close: 'm6 6 12 12M18 6 6 18',
  more: 'M5 12h.01M12 12h.01M19 12h.01',
  plus: 'M12 5v14M5 12h14',
  minus: 'M5 12h14',
  image: 'M4 3h16a1 1 0 0 1 1 1v16a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1Zm-1 14 5-5 4 4 4-6 5 6M8 7h.01',
  video: 'M4 5h11a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1Zm12 5 5-3v10l-5-3',
  audio: 'M10 17V6l10-2v11M10 17a3 3 0 1 1-6 0 3 3 0 0 1 6 0Zm10-2a3 3 0 1 1-6 0 3 3 0 0 1 6 0Z',
  search: 'M16 16l4 4M18 11a7 7 0 1 1-14 0 7 7 0 0 1 14 0Z',
  file: 'M7 3h7l5 5v13H5V3h2m6 0v6h6M8 13h8m-8 4h6',
  folder: 'M3 7V5h6l2 2h10v13H3V7Z',
  home: 'm3 10 9-7 9 7v10h-6v-6H9v6H3V10Z',
  mail: 'M3 5h18v14H3zM3 6l9 7 9-7',
  bell: 'M18 8a6 6 0 0 0-12 0c0 7-3 7-3 9h18c0-2-3-2-3-9m-8 12a2 2 0 0 0 4 0',
  settings: 'M4 7h16M4 17h16M9 4v6m6 4v6',
  inherit: 'M10 2.5h4a1 1 0 0 1 1 1v4a1 1 0 0 1-1 1h-4a1 1 0 0 1-1-1v-4a1 1 0 0 1 1-1ZM12 8.5V12M5 15.5v-2a1.5 1.5 0 0 1 1.5-1.5h11a1.5 1.5 0 0 1 1.5 1.5v2M8 18.5a3 3 0 1 1-6 0 3 3 0 0 1 6 0Zm14 0a3 3 0 1 1-6 0 3 3 0 0 1 6 0Z',
  download: 'M12 3v12m-4-4 4 4 4-4M4 16v5h16v-5',
  upload: 'M12 16V4m-4 4 4-4 4 4M4 17v4h16v-4',
  code: 'm8 6-6 6 6 6m8-12 6 6-6 6m-3-14-2 16',
  comment: 'M21 11.5a7.5 7.5 0 0 1-7.5 7.5H6l-3 2v-9.5A7.5 7.5 0 0 1 10.5 4h3a7.5 7.5 0 0 1 7.5 7.5ZM8 10h8m-8 4h5',
  refresh: 'M20 5v5h-5M4 19v-5h5M5 9a7.5 7.5 0 0 1 13-4l2 4M4 15l2 4a7.5 7.5 0 0 0 13-4',
  clock: 'M12 7v5l3 2M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z',
  trash: 'M4 7h16M9 7V4h6v3m3 0-1 14H7L6 7m4 4v6m4-6v6',
  link: 'm10 14 4-4m-7 1-3 3a4 4 0 0 0 6 6l3-3m-2-10 3-3a4 4 0 0 1 6 6l-3 3',
  star: 'm12 3 2.8 5.7 6.2.9-4.5 4.4 1.1 6.2-5.6-3-5.6 3 1.1-6.2L3 9.6l6.2-.9L12 3Z',
  copy: 'M8 8h12v12H8zM4 16V4h12',
  resize: 'M3 9V3h6m6 0h6v6m0 6v6h-6m-6 0H3v-6',
  move: 'M12 3v18M3 12h18m-12-6 3-3 3 3m-6 12 3 3 3-3M6 9l-3 3 3 3m12-6 3 3-3 3',
  list: 'M9 6h12M9 12h12M9 18h12M4 6h.01M4 12h.01M4 18h.01',
  check: 'M10 6h11m-11 6h11m-11 6h11M3 6l1 1 3-3M3 12l1 1 3-3M3 18l1 1 3-3',
  quote: 'M3 13h6v6H3v-6Zm0 0c0-4 2-6 6-7m6 7h6v6h-6v-6Zm0 0c0-4 2-6 6-7',
  table: 'M3 4h18v16H3zM3 9h18M3 14h18M9 4v16m6-16v16',
  diagram: 'M3 3h7v6H3zM14 15h7v6h-7zM7 9v9h7m2-11h5m-2.5-2.5v5',
  person: 'M20 21v-1a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v1m12-12a4 4 0 1 1-8 0 4 4 0 0 1 8 0Z',
  clip: 'm8 13 7-7a3 3 0 0 1 4 4L9 20a5 5 0 0 1-7-7L12 3m-5 11 8-8m-8 8a2 2 0 0 0 3 3l7-7',
  indent: 'M3 5h18M3 19h18m-9-7h9m-18-3 4 3-4 3',
  key: 'M15 13a5 5 0 1 0-4-8 5 5 0 0 0 .3 6.5L4 19v2h3l2-2v-2h2l2-2 2-2Z',
  monitor: 'M3 4h18v13H3zM8 21h8m-4-4v4',
  sun: 'M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8Zm0-5v2m0 14v2M3 12h2m14 0h2m-3.6-6.4L17 7m-10 10-1.4 1.4m0-12.8L7 7m10 10 1.4 1.4',
  moon: 'M20 15.2A8.8 8.8 0 0 1 8.8 4a9 9 0 1 0 11.2 11.2Z',
  logout: 'M10 4H4v16h6m6-14 5 6-5 6m5-6H9',
}

export function icon(name) {
  const ns = 'http://www.w3.org/2000/svg'
  const svg = document.createElementNS(ns, 'svg')
  for (const [key, value] of Object.entries({
    class: 'ui-icon', viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor',
    'stroke-width': name === 'more' ? 2.8 : 1.7, 'stroke-linecap': 'round',
    'stroke-linejoin': 'round', 'aria-hidden': 'true', focusable: 'false',
  })) svg.setAttribute(key, value)
  const line = document.createElementNS(ns, 'path')
  line.setAttribute('d', paths[name] || paths.file)
  svg.append(line)
  return svg
}

const itemIcons = [
  [/^页内查找$/, 'search'], [/^页面详情$/, 'info'], [/^(页面权限|我的权限|访问申请)$/, 'key'],
  [/^启用审阅发布$/, 'check'], [/^归档页面$/, 'folder'],
  [/删除|回收站$/, 'trash'], [/宽度|全宽/, 'resize'], [/还原|恢复|历史|最近/, 'clock'], [/表格|单元格|表头|整行|整列|插入行|插入列/, 'table'],
  [/分享|链接|引用页面/, 'link'], [/复制/, 'copy'], [/导出|下载|打印/, 'download'], [/导入|上传/, 'upload'],
  [/收藏/, 'star'], [/移动/, 'move'], [/列表|目录/, 'list'],
  [/待办|完成/, 'check'], [/引用/, 'quote'], [/代码|源码|语言/, 'code'],
  [/绘|Draw|Excalidraw|图表|Mermaid/i, 'diagram'], [/成员|账号/, 'person'], [/附件/, 'clip'],
  [/创建|添加|新建/, 'plus'], [/评论/, 'comment'], [/设置|调整/, 'indent'],
]

export function menuIcon(label) {
  const source = originalLabel(label)
  return icon(itemIcons.find(([pattern]) => pattern.test(source))?.[1] || 'file')
}
