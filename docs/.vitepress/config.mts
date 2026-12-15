import { defineConfig } from 'vitepress'

export default defineConfig({
  title: 'kiln',
  description: 'Turn your database schema into a production-ready Go API',
  cleanUrls: true,
  lastUpdated: false,
  head: [
    ['script', { defer: '', src: 'https://analytics.afolayan.com/script.js', 'data-website-id': 'a520754e-7f37-46d3-b8f6-e68e0192428e' }],
    ['meta', { property: 'og:type', content: 'website' }],
    ['meta', { property: 'og:site_name', content: 'kiln' }],
    ['meta', { name: 'twitter:card', content: 'summary' }],
  ],
  themeConfig: {
    nav: [
      { text: 'Getting Started', link: '/getting-started' },
      { text: 'Configuration', link: '/configuration' },
      { text: 'Reference', link: '/reference/cli' },
    ],
    sidebar: [
      { text: 'Getting Started', link: '/getting-started' },
      { text: 'Configuration', link: '/configuration' },
      {
        text: 'Features',
        items: [
          { text: 'Filtering & Sorting', link: '/features/filtering' },
          { text: 'Enum Validation', link: '/features/enums' },
          { text: 'Soft Deletes', link: '/features/soft-deletes' },
          { text: 'Authentication', link: '/features/auth' },
          { text: 'Many-to-Many', link: '/features/many-to-many' },
          { text: 'Chi Router', link: '/features/chi' },
        ],
      },
      {
        text: 'Guides',
        items: [
          { text: 'Schema Evolution', link: '/guides/schema-changes' },
          { text: 'API Evolution', link: '/guides/api-evolution' },
          { text: 'Escape Hatches', link: '/guides/escape-hatches' },
          { text: 'Testing', link: '/guides/testing' },
          { text: 'Brownfield Adoption', link: '/guides/brownfield' },
          { text: 'Bob Plugin Mode', link: '/guides/bob-plugin' },
        ],
      },
      {
        text: 'Reference',
        items: [
          { text: 'CLI', link: '/reference/cli' },
          { text: 'Generated Files', link: '/reference/generated-files' },
          { text: 'kiln.yaml', link: '/reference/config-reference' },
        ],
      },
    ],
    socialLinks: [{ icon: 'github', link: 'https://github.com/fisayoafolayan/kiln' }],
  },
})
