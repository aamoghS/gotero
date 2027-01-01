import { defineConfig } from 'vitepress'

const repo = 'https://github.com/aamoghS/gotero'

export default defineConfig({
  lang: 'en-US',
  title: 'gotero',
  description: 'Go client and command line tool for the Zotero Web API v3.',
  base: '/gotero/',
  // Published URLs end in .html. Turning this on breaks existing links.
  cleanUrls: false,
  head: [['link', { rel: 'icon', type: 'image/svg+xml', href: '/gotero/favicon.svg' }]],
  markdown: {
    theme: { light: 'github-light-high-contrast', dark: 'github-dark-default' },
  },
  themeConfig: {
    logo: '/favicon.svg',
    nav: [{ text: 'pkg.go.dev', link: 'https://pkg.go.dev/github.com/aamoghS/gotero/v3/zotero' }],
    socialLinks: [{ icon: 'github', link: repo }],
    sidebar: [
      {
        text: 'Library',
        items: [
          { text: 'Getting started', link: '/getting-started' },
          { text: 'Reading', link: '/reading' },
          { text: 'Writing', link: '/writing' },
          { text: 'Files', link: '/files' },
          { text: 'Zotero desktop', link: '/local-api' },
          { text: 'My Publications', link: '/publications' },
        ],
      },
      {
        text: 'Reference',
        items: [
          { text: 'Errors', link: '/errors' },
          { text: 'Command line', link: '/cli' },
          { text: 'Zotero plugin', link: '/plugin' },
        ],
      },
      {
        text: 'Project',
        items: [{ text: 'Contributing', link: '/contributing' }],
      },
    ],
    outline: [2, 3],
    search: { provider: 'local' },
    editLink: { pattern: `${repo}/edit/master/docs/:path`, text: 'Edit on GitHub' },
  },
})
