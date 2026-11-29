// @ts-check
import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

export default defineConfig({
  integrations: [
    starlight({
      title: 'NanoGate',
      description: 'A lightweight MCP Gateway that multiplexes many MCP servers behind one endpoint.',
      social: [
        { icon: 'github', label: 'GitHub', href: 'https://github.com/fiandev/nanogate' },
      ],
      sidebar: [
        {
          label: 'Start here',
          items: [
            { slug: 'getting-started' },
            { slug: 'installation' },
          ],
        },
        {
          label: 'Concepts',
          items: [
            { slug: 'concepts/architecture' },
            { slug: 'concepts/ram-optimization' },
            { slug: 'concepts/namespacing' },
          ],
        },
        {
          label: 'Guides',
          items: [
            { slug: 'guides/stdio-mode' },
            { slug: 'guides/http-mode' },
            { slug: 'guides/adding-servers' },
            { slug: 'guides/security' },
            { slug: 'guides/troubleshooting' },
          ],
        },
        {
          label: 'Reference',
          items: [
            { slug: 'reference/configuration' },
            { slug: 'reference/cli' },
          ],
        },
        { slug: 'roadmap' },
      ],
    }),
  ],
});
