import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vitepress'

const repository = 'https://github.com/postgres-migration-planner/pgmp'
const repositoryRoot = fileURLToPath(new URL('../../', import.meta.url))
const siteRoot = `${repositoryRoot}site/`

/** The text between `<!-- #region name -->` and `<!-- #endregion name -->` in the README. */
function readmeRegion(name: string): string {
  const readme = readFileSync(`${repositoryRoot}README.md`, 'utf8')
  const start = `<!-- #region ${name} -->`
  const from = readme.indexOf(start)
  const to = readme.indexOf(`<!-- #endregion ${name} -->`)
  if (from < 0 || to < from) throw new Error(`README.md has no region "${name}"`)
  return readme.slice(from + start.length, to).trim()
}

// The README links to two repository files that are not pages of the site.
const repositoryFiles: Record<string, string> = {
  'CONTRIBUTING.md': `${repository}/blob/main/CONTRIBUTING.md`,
  'LICENSE.md': `${repository}/blob/main/LICENSE.md`,
}

// The footer is the README's own license, origin and trademark paragraphs.
const footerParagraphs = readmeRegion('license-and-origin')
  .split(/\n\s*\n/)
  .map((paragraph) =>
    paragraph
      .replace(/\s+/g, ' ')
      .replace(
        /\[([^\]]+)\]\(([^)]+)\)/g,
        (_, text: string, target: string) => `<a href="${repositoryFiles[target] ?? target}">${text}</a>`,
      ),
  )

const doc = (file: string) => `/docs/${file}`

// Two bars and an arrow: a plan from one schema to another.
const logo = `data:image/svg+xml,${encodeURIComponent(
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="7" fill="#0f766e"/><path d="M8 11h10M8 21h16M20 7l5 4-5 4" fill="none" stroke="#fff" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round"/></svg>',
)}`

export default defineConfig({
  title: 'Postgres Migration Planner',
  description:
    'Declare a PostgreSQL schema as SQL files and get an ordered migration plan that uses online operations and names its risks.',
  lang: 'en-US',
  cleanUrls: true,

  // The texts stay where they are: the repository root is the source directory,
  // and only the landing page is served from another place.
  srcDir: '..',
  srcExclude: [
    '**/node_modules/**',
    'CLAUDE.md',
    'CODE_OF_CONDUCT.md',
    'CONTRIBUTING.md',
    'LICENSE.md',
    '.github/**',
    'build/**',
    'cmd/**',
    'internal/**',
    'pkg/**',
    'scripts/**',
  ],
  rewrites: { 'site/index.md': 'index.md' },

  // A broken link between pages fails the build (the default).
  ignoreDeadLinks: false,

  // The pages are files outside this directory, so the imports that VitePress
  // generates for them ("vue") are resolved as if they were made from here.
  vite: {
    plugins: [
      {
        name: 'resolve-imports-of-pages-from-the-site',
        enforce: 'pre',
        resolveId(source, importer, options) {
          if (!importer || importer.startsWith(siteRoot) || !/^vue(\/|$)/.test(source)) return null
          return this.resolve(source, `${siteRoot}package.json`, { ...options, skipSelf: true })
        },
      },
    ],
  },

  head: [['link', { rel: 'icon', type: 'image/svg+xml', href: logo }]],

  markdown: {
    config(md) {
      // Links to repository files that are not pages go to GitHub.
      md.core.ruler.push('repository-file-links', (state) => {
        for (const block of state.tokens) {
          for (const token of block.children ?? []) {
            if (token.type !== 'link_open') continue
            const target = token.attrGet('href')
            if (target && repositoryFiles[target]) token.attrSet('href', repositoryFiles[target])
          }
        }
      })
    },
  },

  themeConfig: {
    logo,
    nav: [
      { text: 'Get started', link: '/README' },
      { text: 'Using it', link: doc('command-line-reference-commands-flags-and-output-formats') },
      { text: 'How it works', link: doc('online-migration-techniques-and-statement-timeouts') },
      { text: 'Hazards', link: doc('migration-hazards-what-each-type-means-and-when-a-plan-carries-it') },
      {
        text: 'Privileges',
        link: doc('privileges-default-privileges-and-ownership-what-is-planned-and-what-a-new-object-starts-with'),
      },
      { text: 'Limits', link: doc('migrations-the-tool-refuses-and-the-limits-of-ordering-and-re-creation') },
    ],
    sidebar: [
      {
        text: 'Get started',
        items: [{ text: 'Install, first run and overview', link: '/README' }],
      },
      {
        text: 'Using it',
        items: [
          { text: 'Command line', link: doc('command-line-reference-commands-flags-and-output-formats') },
          { text: 'Go library', link: doc('using-the-go-library-to-generate-review-and-apply-plans') },
          { text: 'CI and drift', link: doc('detecting-drift-between-a-database-and-its-declared-schema') },
          {
            text: 'Temporary databases',
            link: doc('temporary-databases-what-the-tool-creates-on-your-server-and-how-to-clean-up'),
          },
        ],
      },
      {
        text: 'How it works',
        items: [
          { text: 'Stops', link: doc('stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it') },
          { text: 'Online techniques', link: doc('online-migration-techniques-and-statement-timeouts') },
          {
            text: 'Validation',
            link: doc('how-a-plan-is-validated-against-a-temporary-database-and-what-validation-proves'),
          },
          {
            text: 'Functions, types and dependents',
            link: doc('functions-procedures-types-and-the-objects-that-depend-on-them'),
          },
          { text: 'Views', link: doc('views-materialized-views-and-relations-that-change-kind') },
          {
            text: 'Generated columns',
            link: doc('generated-columns-how-a-changed-expression-is-planned-and-when-it-is-refused'),
          },
          {
            text: 'Check constraints',
            link: doc('check-constraints-that-call-functions-ordering-and-the-correctness-hazard'),
          },
          { text: 'Row-level security policies', link: doc('row-level-security-policies-how-they-are-ordered-and-changed') },
          { text: 'Plans that converge', link: doc('expressions-that-parse-back-into-the-object-they-were-read-from') },
        ],
      },
      {
        text: 'Hazards',
        items: [{ text: 'Hazard types', link: doc('migration-hazards-what-each-type-means-and-when-a-plan-carries-it') }],
      },
      {
        text: 'Privileges',
        items: [
          {
            text: 'Privileges and ownership',
            link: doc('privileges-default-privileges-and-ownership-what-is-planned-and-what-a-new-object-starts-with'),
          },
        ],
      },
      {
        text: 'Limits',
        items: [
          { text: 'What is refused', link: doc('migrations-the-tool-refuses-and-the-limits-of-ordering-and-re-creation') },
          {
            text: 'What is not planned',
            link: doc('what-a-plan-does-not-see-and-which-objects-the-schema-model-does-not-hold'),
          },
        ],
      },
    ],
    socialLinks: [{ icon: 'github', link: repository }],
    search: { provider: 'local' },
    outline: { level: [2, 4] },
    footer: { message: footerParagraphs.join('<br>') },
  },
})
