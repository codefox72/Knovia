// Mirror the localized HTML served by Go for Vite-only browser fixtures.
export const chineseInterface = {
  name: 'chinese-interface',
  transformIndexHtml: html => html.replace('lang="en"', 'lang="zh-CN"'),
}
